package ffbin

import (
	"strings"
	"testing"
)

func TestParseProgress(t *testing.T) {
	in := "frame=10\nout_time_us=5000000\nout_time_ms=10000000\nout_time_us=N/A\nprogress=continue\nout_time_us=30000000\nprogress=end\n"
	var got []float64
	ParseProgress(strings.NewReader(in), 20, func(f float64) { got = append(got, f) })
	want := []float64{0.25, 0.5, 1, 1}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestTailBuffer(t *testing.T) {
	tb := &tailBuffer{max: 5}
	tb.Write([]byte("hello "))
	tb.Write([]byte("world"))
	if tb.String() != "world" {
		t.Fatalf("got %q", tb.String())
	}
}

func TestEmbeddedManifestState(t *testing.T) {
	if _, err := EmbeddedManifest(); err == nil {
		t.Skip("binary built with embedded ffmpeg")
	}
}
