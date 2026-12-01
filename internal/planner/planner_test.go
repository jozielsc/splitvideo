package planner

import (
	"errors"
	"math"
	"testing"

	"splitvideo/internal/probe"
)

// synth builds an interleaved video(stream 0)+audio(stream 1) packet list.
// Video: 30 fps, a keyframe every gop frames. Audio: ~47 packets/s.
type synthOpts struct {
	frames    int
	gop       int
	keySize   int64
	frameSize int64
	audio     bool
	openGOP   bool // emit two leading B-frames (pts before the keyframe) after each non-first keyframe
}

func synth(o synthOpts) []probe.Packet {
	var pkts []probe.Packet
	const vtb = 1.0 / 30
	const atb = 1024.0 / 48000
	aNext := 0
	for f := 0; f < o.frames; f++ {
		t := float64(f) * vtb
		for o.audio && float64(aNext)*atb <= t {
			at := float64(aNext) * atb
			pkts = append(pkts, probe.Packet{Stream: 1, PTS: int64(aNext) * 1024, DTS: int64(aNext) * 1024,
				PTSTime: at, DTSTime: at, Size: 300, Key: true})
			aNext++
		}
		key := f%o.gop == 0
		size := o.frameSize
		if key {
			size = o.keySize
		}
		pts := int64(f)
		if o.openGOP && f > o.gop && (f%o.gop == 1 || f%o.gop == 2) {
			// leading pictures of the keyframe just before: displayed before it
			pts = int64(f - 3)
		}
		pkts = append(pkts, probe.Packet{Stream: 0, PTS: pts, DTS: int64(f), PTSTime: float64(pts) * vtb,
			DTSTime: t, Size: size, Key: key})
	}
	return pkts
}

func totalDuration(pkts []probe.Packet) float64 {
	m := 0.0
	for _, p := range pkts {
		if p.PTSTime > m {
			m = p.PTSTime
		}
	}
	return m
}

func checkInvariants(t *testing.T, pkts []probe.Packet, ref int, pr Params, plan *Plan) {
	t.Helper()
	safe := SafeCuts(pkts, ref)
	if len(plan.Parts) == 0 {
		t.Fatal("plan has no parts")
	}
	if plan.Parts[0].StartPacket != 0 {
		t.Fatalf("first part starts at %d, want 0", plan.Parts[0].StartPacket)
	}
	if last := plan.Parts[len(plan.Parts)-1]; last.EndPacket != len(pkts) {
		t.Fatalf("last part ends at %d, want %d (packets lost at the end)", last.EndPacket, len(pkts))
	}
	if len(plan.Frames) != len(plan.Parts)-1 {
		t.Fatalf("frames=%d parts=%d", len(plan.Frames), len(plan.Parts))
	}
	var covered int
	for k, p := range plan.Parts {
		covered += p.EndPacket - p.StartPacket
		if p.EndPacket <= p.StartPacket {
			t.Fatalf("part %d empty", k)
		}
		if k > 0 {
			if plan.Parts[k-1].EndPacket != p.StartPacket {
				t.Fatalf("gap/overlap between part %d and %d", k-1, k)
			}
			if !safe[p.StartPacket] {
				t.Fatalf("part %d starts on unsafe packet %d", k, p.StartPacket)
			}
			if pkts[p.StartPacket].Stream != ref || !pkts[p.StartPacket].Key {
				t.Fatalf("part %d does not start on a reference keyframe", k)
			}
			if plan.Frames[k-1] != p.StartFrame {
				t.Fatalf("frames[%d]=%d, part start frame=%d", k-1, plan.Frames[k-1], p.StartFrame)
			}
			if plan.Parts[k-1].EndTime != p.StartTime {
				t.Fatalf("time gap between parts %d and %d", k-1, k)
			}
		}
		if p.EstBytes > int64(float64(pr.Limit)*(1-pr.Margin))-pr.Reduction[k] {
			t.Fatalf("part %d estimated %d bytes over budget", k, p.EstBytes)
		}
		// Greedy: the next safe cut after this part's end would not fit.
		if k+1 < len(plan.Parts) {
			var bytes int64
			for i := p.StartPacket; i < len(pkts); i++ {
				if i > p.EndPacket && safe[i] {
					if bytes+pr.FixedOverhead <= int64(float64(pr.Limit)*(1-pr.Margin))-pr.Reduction[k] {
						t.Fatalf("part %d could have extended to safe cut %d", k, i)
					}
					break
				}
				bytes += pkts[i].Size + pr.PerPacketOverhead
			}
		}
	}
	if covered != len(pkts) {
		t.Fatalf("covered %d packets, want %d", covered, len(pkts))
	}
	// Frame numbers must match the reference stream order.
	n := 0
	for i, pk := range pkts {
		if pk.Stream != ref {
			continue
		}
		for k, part := range plan.Parts {
			if part.StartPacket == i && k > 0 && part.StartFrame != n {
				t.Fatalf("part %d start frame %d, want %d", k, part.StartFrame, n)
			}
		}
		n++
	}
}

func TestSplitsWithoutLoss(t *testing.T) {
	for _, tc := range []struct {
		name  string
		o     synthOpts
		limit int64
	}{
		{"gop2s_audio", synthOpts{frames: 30 * 600, gop: 60, keySize: 60_000, frameSize: 8_000, audio: true}, 5_000_000},
		{"gop1s_no_audio", synthOpts{frames: 30 * 300, gop: 30, keySize: 40_000, frameSize: 5_000}, 2_000_000},
		{"long_gop", synthOpts{frames: 30 * 900, gop: 300, keySize: 90_000, frameSize: 6_000, audio: true}, 10_000_000},
		{"tight_limit", synthOpts{frames: 30 * 120, gop: 30, keySize: 30_000, frameSize: 4_000, audio: true}, 300_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkts := synth(tc.o)
			pr := DefaultParams(tc.limit)
			plan, err := Make(Input{Packets: pkts, RefStream: 0, Duration: totalDuration(pkts)}, pr)
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Parts) < 2 {
				t.Fatalf("expected several parts, got %d", len(plan.Parts))
			}
			checkInvariants(t, pkts, 0, pr, plan)
			for _, p := range plan.Parts {
				t.Logf("part %d: packets [%d,%d) frame %d %.2fs-%.2fs est %d B", p.Index, p.StartPacket, p.EndPacket, p.StartFrame, p.StartTime, p.EndTime, p.EstBytes)
			}
		})
	}
}

func TestFitsInOnePart(t *testing.T) {
	pkts := synth(synthOpts{frames: 300, gop: 30, keySize: 10_000, frameSize: 1_000, audio: true})
	plan, err := Make(Input{Packets: pkts, RefStream: 0, Duration: 10}, DefaultParams(50_000_000))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Parts) != 1 || len(plan.Frames) != 0 {
		t.Fatalf("got %d parts, frames %v", len(plan.Parts), plan.Frames)
	}
	if plan.Parts[0].EndTime != 10 {
		t.Fatalf("end time %v", plan.Parts[0].EndTime)
	}
}

func TestGOPTooLarge(t *testing.T) {
	// One GOP of 300 frames * 6 KB ≈ 1.8 MB; limit 1 MB cannot hold it.
	pkts := synth(synthOpts{frames: 900, gop: 300, keySize: 90_000, frameSize: 6_000})
	_, err := Make(Input{Packets: pkts, RefStream: 0, Duration: 30}, DefaultParams(1_000_000))
	var g *GOPTooLargeError
	if !errors.As(err, &g) {
		t.Fatalf("want GOPTooLargeError, got %v", err)
	}
	if g.At != 0 || g.Bytes <= g.Budget {
		t.Fatalf("unexpected error details: %+v", g)
	}
}

func TestGOPTooLargeLaterInFile(t *testing.T) {
	pkts := synth(synthOpts{frames: 600, gop: 30, keySize: 20_000, frameSize: 2_000})
	// Make the GOP starting at frame 300 (t=10s) huge.
	for i := range pkts {
		if pkts[i].DTS >= 300 && pkts[i].DTS < 330 {
			pkts[i].Size = 100_000
		}
	}
	_, err := Make(Input{Packets: pkts, RefStream: 0, Duration: 20}, DefaultParams(1_000_000))
	var g *GOPTooLargeError
	if !errors.As(err, &g) {
		t.Fatalf("want GOPTooLargeError, got %v", err)
	}
	if math.Abs(g.At-10) > 1e-9 {
		t.Fatalf("At=%v, want 10", g.At)
	}
}

func TestOpenGOPKeyframesAreNotCutPoints(t *testing.T) {
	pkts := synth(synthOpts{frames: 30 * 120, gop: 30, keySize: 30_000, frameSize: 4_000, openGOP: true})
	safe := SafeCuts(pkts, 0)
	for i, p := range pkts {
		if p.Key && p.DTS > 0 && safe[i] {
			t.Fatalf("open-GOP keyframe at dts %d marked safe", p.DTS)
		}
	}
	// Only the first keyframe is safe, so a split is impossible.
	_, err := Make(Input{Packets: pkts, RefStream: 0, Duration: 120}, DefaultParams(500_000))
	var g *GOPTooLargeError
	if !errors.As(err, &g) {
		t.Fatalf("want GOPTooLargeError for open-GOP-only file, got %v", err)
	}
}

func TestMixedOpenAndClosedGOP(t *testing.T) {
	pkts := synth(synthOpts{frames: 30 * 120, gop: 30, keySize: 30_000, frameSize: 4_000})
	// Turn every other GOP into an open GOP (leading picture right after the keyframe).
	for i := range pkts {
		p := &pkts[i]
		if p.Stream == 0 && p.DTS%60 == 31 {
			p.PTS = p.DTS - 5
		}
	}
	pr := DefaultParams(600_000)
	plan, err := Make(Input{Packets: pkts, RefStream: 0, Duration: 120}, pr)
	if err != nil {
		t.Fatal(err)
	}
	checkInvariants(t, pkts, 0, pr, plan)
	for _, p := range plan.Parts[1:] {
		if pkts[p.StartPacket].DTS%60 == 30 {
			t.Fatalf("cut on open-GOP keyframe at dts %d", pkts[p.StartPacket].DTS)
		}
	}
}

func TestAudioOnly(t *testing.T) {
	var pkts []probe.Packet
	for i := 0; i < 50_000; i++ {
		ts := float64(i) * 1024 / 48000
		pkts = append(pkts, probe.Packet{Stream: 0, PTS: int64(i) * 1024, DTS: int64(i) * 1024, PTSTime: ts, DTSTime: ts, Size: 400, Key: true})
	}
	pr := DefaultParams(5_000_000)
	plan, err := Make(Input{Packets: pkts, RefStream: 0, Duration: totalDuration(pkts)}, pr)
	if err != nil {
		t.Fatal(err)
	}
	checkInvariants(t, pkts, 0, pr, plan)
}

func TestReductionShrinksPart(t *testing.T) {
	pkts := synth(synthOpts{frames: 30 * 300, gop: 30, keySize: 30_000, frameSize: 4_000, audio: true})
	pr := DefaultParams(3_000_000)
	base, err := Make(Input{Packets: pkts, RefStream: 0, Duration: 300}, pr)
	if err != nil {
		t.Fatal(err)
	}
	pr.Reduction = map[int]int64{1: 400_000}
	red, err := Make(Input{Packets: pkts, RefStream: 0, Duration: 300}, pr)
	if err != nil {
		t.Fatal(err)
	}
	checkInvariants(t, pkts, 0, pr, red)
	if red.Parts[0].EndPacket != base.Parts[0].EndPacket {
		t.Fatal("part 0 should not change")
	}
	if red.Parts[1].EstBytes >= base.Parts[1].EstBytes {
		t.Fatalf("part 1 not reduced: %d >= %d", red.Parts[1].EstBytes, base.Parts[1].EstBytes)
	}
}

func TestNoReference(t *testing.T) {
	pkts := []probe.Packet{{Stream: 1, Size: 10, Key: true}}
	if _, err := Make(Input{Packets: pkts, RefStream: 0}, DefaultParams(1000)); !errors.Is(err, ErrNoReference) {
		t.Fatalf("got %v", err)
	}
}
