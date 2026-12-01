package report

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFormatting(t *testing.T) {
	cases := map[string]string{
		Clock(0):          "00:00:00.000",
		Clock(3725.5):     "01:02:05.500",
		Clock(59.9996):    "00:01:00.000",
		Int(0):            "0",
		Int(999):          "999",
		Int(1000):         "1.000",
		Int(24871552):     "24.871.552",
		Int(-1234567):     "-1.234.567",
		MB(24871552):      "24,87",
		Bytes(25_000_000): "25,00 MB (25.000.000 bytes)",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}

func TestHashFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x")
	os.WriteFile(p, []byte("abc"), 0o644)
	h, err := HashFile(context.Background(), p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if h != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal(h)
	}
}

func TestWriteReport(t *testing.T) {
	d := Data{
		Generated: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), AppVersion: "1.0.0",
		SourcePath: "/v/audiencia.mp4", SourceSize: 80_000_000, SourceSHA256: "aa", SourceDuration: 1200,
		Limit: 25_000_000,
		Parts: []Part{{Name: "audiencia_parte1de2.mp4", Start: 0, End: 600.5, Size: 24_000_000, SHA256: "bb"},
			{Name: "audiencia_parte2de2.mp4", Start: 600.5, End: 1200, Size: 23_000_000, SHA256: "cc"}},
		Streams:       []StreamCheck{{Type: "vídeo", Codec: "h264", Original: 36000, Parts: 36000}},
		DurationParts: 1200,
	}
	var b strings.Builder
	if err := WriteText(&b, d, "audiencia.sha256"); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"00:10:00.500 → 00:20:00.000", "36.000 = soma das partes 36.000  [OK]", "sem lacunas nem repetições", `sha256sum -c "audiencia.sha256"`} {
		if !strings.Contains(out, want) {
			t.Errorf("report missing %q\n%s", want, out)
		}
	}
	var s strings.Builder
	WriteSHA256(&s, d)
	if s.String() != "bb  audiencia_parte1de2.mp4\ncc  audiencia_parte2de2.mp4\n" {
		t.Fatalf("%q", s.String())
	}
	d.Streams[0].Parts = 35999
	if d.IntegrityOK() {
		t.Fatal("integrity must fail on count mismatch")
	}
}
