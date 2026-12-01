// Package planner decides where to cut a media file so that every part stays
// under a byte limit without losing or repeating any packet.
//
// Cuts are only placed on "safe" keyframes of the reference stream: keyframes
// whose following frames (until the next keyframe) do not reference anything
// before them. Each part ends right before the last safe keyframe that still
// fits in the budget, and the next part starts exactly on it.
package planner

import (
	"errors"
	"fmt"
	"math"

	"splitvideo/internal/probe"
)

// Defaults for the container overhead model. They are deliberately
// conservative; the splitter verifies real sizes and tightens the budget of
// any part that still ends up too large.
const (
	DefaultMargin            = 0.02     // 2% of the limit kept free
	DefaultFixedOverhead     = 64 << 10 // headers, moov/cues, faststart padding
	DefaultPerPacketOverhead = 24       // index/sample-table bytes per packet
)

// Params configures a plan.
type Params struct {
	Limit             int64 // max bytes per part (hard limit)
	Margin            float64
	FixedOverhead     int64
	PerPacketOverhead int64
	// Reduction lowers the budget of specific parts (0-based index), used by
	// the splitter when a produced part turned out larger than estimated.
	Reduction map[int]int64
}

// DefaultParams returns params with the default overhead model.
func DefaultParams(limit int64) Params {
	return Params{
		Limit:             limit,
		Margin:            DefaultMargin,
		FixedOverhead:     DefaultFixedOverhead,
		PerPacketOverhead: DefaultPerPacketOverhead,
	}
}

func (p Params) budget(part int) int64 {
	b := int64(float64(p.Limit)*(1-p.Margin)) - p.FixedOverhead
	if p.Reduction != nil {
		b -= p.Reduction[part]
	}
	return b
}

// Part is one planned output file.
type Part struct {
	Index       int     // 0-based
	StartPacket int     // first packet (index into the packet list)
	EndPacket   int     // one past the last packet
	StartFrame  int     // reference-stream frame number where the part starts
	StartTime   float64 // seconds, original timeline (reference stream pts)
	EndTime     float64 // seconds, original timeline
	EstBytes    int64   // estimated size including overhead
}

// Duration of the part in seconds.
func (p Part) Duration() float64 { return p.EndTime - p.StartTime }

// Plan is the result of planning.
type Plan struct {
	Parts []Part
	// Frames is the list for ffmpeg's -segment_frames: the reference frame
	// number at which each part after the first starts.
	Frames []int
}

// GOPTooLargeError means a stretch between two safe keyframes is larger than
// the budget, so it cannot be split without re-encoding.
type GOPTooLargeError struct {
	At     float64 // seconds where the oversized stretch starts
	Bytes  int64   // bytes needed until the next safe keyframe (or the budget overrun)
	Budget int64
}

func (e *GOPTooLargeError) Error() string {
	return fmt.Sprintf("trecho entre keyframes a partir de %.3fs excede o limite (%d bytes > %d bytes disponíveis)", e.At, e.Bytes, e.Budget)
}

// ErrNoReference is returned when there is no packet of the reference stream.
var ErrNoReference = errors.New("nenhum pacote do stream de referência")

// Input is what the planner needs to know about the file.
type Input struct {
	Packets   []probe.Packet // only packets of copied streams, demux order
	RefStream int            // input stream index of the reference stream
	StartTime float64        // container start time in seconds (usually 0)
	Duration  float64        // total duration in seconds (for the last part's end)
}

// SafeCuts returns, for each packet index, whether a part may start there:
// it must be a keyframe of the reference stream that does not start an open
// GOP (no later reference packet before the next keyframe has a smaller pts).
func SafeCuts(pkts []probe.Packet, ref int) []bool {
	safe := make([]bool, len(pkts))
	// Indices of reference-stream packets, in decode order.
	var refIdx []int
	for i, p := range pkts {
		if p.Stream == ref {
			refIdx = append(refIdx, i)
		}
	}
	for n, i := range refIdx {
		k := pkts[i]
		if !k.Key {
			continue
		}
		ok := true
		kp := k.PTS
		if kp == probe.NoTS {
			kp = k.DTS
		}
		for _, j := range refIdx[n+1:] {
			q := pkts[j]
			if q.Key {
				break
			}
			qp := q.PTS
			if qp == probe.NoTS {
				qp = q.DTS
			}
			if kp != probe.NoTS && qp != probe.NoTS && qp < kp {
				ok = false // leading picture: depends on the previous GOP
				break
			}
		}
		safe[i] = ok
	}
	return safe
}

// Make computes the cut plan.
func Make(in Input, p Params) (*Plan, error) {
	pkts := in.Packets
	if p.Limit <= 0 {
		return nil, fmt.Errorf("limite inválido: %d", p.Limit)
	}
	hasRef := false
	for _, pk := range pkts {
		if pk.Stream == in.RefStream {
			hasRef = true
			break
		}
	}
	if !hasRef {
		return nil, ErrNoReference
	}

	safe := SafeCuts(pkts, in.RefStream)

	// prefix[i] = estimated bytes of packets [0, i).
	prefix := make([]int64, len(pkts)+1)
	for i, pk := range pkts {
		prefix[i+1] = prefix[i] + pk.Size + p.PerPacketOverhead
	}
	// refFrame[i] = reference frame number of packet i (only meaningful for ref packets).
	refFrame := make([]int, len(pkts))
	n := 0
	for i, pk := range pkts {
		if pk.Stream == in.RefStream {
			refFrame[i] = n
			n++
		}
	}

	var starts []int // packet index where each part starts
	start := 0
	lastSafe := -1 // last safe cut inside the current part (after start) that fits
	starts = append(starts, 0)
	for i := 0; i < len(pkts); i++ {
		budget := p.budget(len(starts) - 1)
		if budget <= 0 {
			return nil, &GOPTooLargeError{At: partStartTime(pkts, in.RefStream, start), Bytes: 0, Budget: budget}
		}
		if i != start && safe[i] && prefix[i]-prefix[start] <= budget {
			lastSafe = i
		}
		if prefix[i+1]-prefix[start] > budget {
			if lastSafe <= start {
				need := prefix[nextSafe(safe, i+1)] - prefix[start]
				return nil, &GOPTooLargeError{At: partStartTime(pkts, in.RefStream, start), Bytes: need, Budget: budget}
			}
			start = lastSafe
			starts = append(starts, start)
			lastSafe = -1
			// Re-examine packets of the new part from its start so that safe
			// cuts between the new start and i are considered.
			i = start - 1
			continue
		}
	}

	plan := &Plan{}
	for k, s := range starts {
		end := len(pkts)
		if k+1 < len(starts) {
			end = starts[k+1]
		}
		part := Part{
			Index:       k,
			StartPacket: s,
			EndPacket:   end,
			StartFrame:  refFrame[s],
			StartTime:   partStartTime(pkts, in.RefStream, s),
			EstBytes:    prefix[end] - prefix[s] + p.FixedOverhead,
		}
		if k == 0 {
			part.StartFrame = 0
			part.StartTime = in.StartTime
		}
		plan.Parts = append(plan.Parts, part)
		if k > 0 {
			plan.Frames = append(plan.Frames, part.StartFrame)
		}
	}
	for k := range plan.Parts {
		if k+1 < len(plan.Parts) {
			plan.Parts[k].EndTime = plan.Parts[k+1].StartTime
		} else {
			plan.Parts[k].EndTime = in.StartTime + in.Duration
		}
	}
	return plan, nil
}

// partStartTime returns the presentation time of the first reference packet
// at or after packet index s.
func partStartTime(pkts []probe.Packet, ref, s int) float64 {
	for i := s; i < len(pkts); i++ {
		if pkts[i].Stream == ref {
			t := pkts[i].Time()
			if math.IsNaN(t) {
				return 0
			}
			return t
		}
	}
	return 0
}

func nextSafe(safe []bool, from int) int {
	for i := from; i < len(safe); i++ {
		if safe[i] {
			return i
		}
	}
	return len(safe)
}
