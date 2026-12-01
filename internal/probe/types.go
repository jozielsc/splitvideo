// Package probe reads media information and packet lists through ffprobe.
package probe

import "math"

// NoTS marks a missing timestamp (ffprobe prints "N/A").
const NoTS int64 = math.MinInt64

// Packet is one demuxed packet, in demux (decode) order.
type Packet struct {
	Stream  int     // input stream index
	PTS     int64   // presentation timestamp in stream time base (NoTS if absent)
	DTS     int64   // decode timestamp in stream time base (NoTS if absent)
	PTSTime float64 // presentation time in seconds (NaN if absent)
	DTSTime float64 // decode time in seconds (NaN if absent)
	Size    int64   // payload size in bytes
	Key     bool    // keyframe flag ('K')
}

// Time returns the best known time of the packet in seconds (pts, else dts).
func (p Packet) Time() float64 {
	if !math.IsNaN(p.PTSTime) {
		return p.PTSTime
	}
	return p.DTSTime
}

// Stream describes one input stream.
type Stream struct {
	Index       int
	CodecType   string // video, audio, subtitle, data, attachment
	CodecName   string
	AttachedPic bool // cover art: not real video content
	Width       int
	Height      int
	TimeBase    string
}

// Info describes an input file.
type Info struct {
	Path       string
	FormatName string  // e.g. "mov,mp4,m4a,3gp,3g2,mj2"
	StartTime  float64 // container start time in seconds
	Duration   float64
	Size       int64
	Streams    []Stream
}

// IsVideo reports whether the stream carries real video (not cover art).
func (s Stream) IsVideo() bool { return s.CodecType == "video" && !s.AttachedPic }

// RefStream returns the index of the stream used as cutting reference:
// the first real video stream, or the first audio stream for audio-only files.
// ok is false when neither exists.
func (in Info) RefStream() (idx int, ok bool) {
	for _, s := range in.Streams {
		if s.IsVideo() {
			return s.Index, true
		}
	}
	for _, s := range in.Streams {
		if s.CodecType == "audio" {
			return s.Index, true
		}
	}
	return -1, false
}

// Copied reports whether the stream is copied into the parts
// (real video and audio; subtitles/data/cover art are not).
func (s Stream) Copied() bool { return s.IsVideo() || s.CodecType == "audio" }
