package splitter

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPartName(t *testing.T) {
	cases := []struct {
		base string
		i, n int
		want string
	}{
		{"audiencia", 1, 5, "audiencia_parte01de05.mp4"},
		{"audiencia", 12, 120, "audiencia_parte012de120.mp4"},
		{"50%_final", 3, 3, "50%_final_parte03de03.mp4"},
	}
	for _, c := range cases {
		if got := partName(c.base, c.i, c.n, ".mp4"); got != c.want {
			t.Errorf("partName(%q,%d,%d)=%q want %q", c.base, c.i, c.n, got, c.want)
		}
	}
}

func TestFindExisting(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{
		"aud_parte01de02.mp4", "aud_parte02de02.mp4", "aud_relatorio.txt", "aud.sha256", // previous run
		"aud.mp4", "aud_parte1.mp4", "aud_partes.txt", "aud2_parte01de02.mp4", "outro_parte01de02.mp4", // unrelated
	} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	got, err := findExisting(dir, "aud")
	if err != nil {
		t.Fatal(err)
	}
	for i := range got {
		got[i] = filepath.Base(got[i])
	}
	slices.Sort(got)
	want := []string{"aud.sha256", "aud_parte01de02.mp4", "aud_parte02de02.mp4", "aud_relatorio.txt"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestMuxerFor(t *testing.T) {
	if muxerFor(".MP4") != "mp4" || muxerFor(".mkv") != "matroska" || muxerFor(".dav") != "" {
		t.Fatal("muxer mapping")
	}
}

func TestTrackerMonotonic(t *testing.T) {
	var got []Progress
	tr := newTracker("x", true, func(p Progress) { got = append(got, p) })
	tr.set(StageAnalyze, 1)
	tr.set(StageConvert, 0.5)
	tr.set(StageSplit, 1)
	tr.set(StageSplit, 0) // retry must not move the bar back
	tr.set(StageHash, 1)
	tr.set(StageDone, 1)
	for i := 1; i < len(got); i++ {
		if got[i].Fraction < got[i-1].Fraction {
			t.Fatalf("progress went backwards: %v", got)
		}
	}
	if got[len(got)-1].Fraction != 1 || got[len(got)-2].Fraction != 1 {
		t.Fatalf("final fraction %v", got)
	}
	if f := got[1].Fraction; f < 0.15 || f > 0.6 {
		t.Fatalf("convert midpoint fraction %v", f)
	}
}
