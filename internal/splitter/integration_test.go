//go:build integration

// Integration tests: need ffmpeg/ffprobe (SPLITVIDEO_FFMPEG_DIR, embedded, or PATH).
// Run with: make test-integration
package splitter

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"splitvideo/internal/ffbin"
)

func tools(t *testing.T) ffbin.Tools {
	t.Helper()
	tl, err := ffbin.Resolve()
	if err != nil {
		t.Skipf("ffmpeg indisponível: %v", err)
	}
	return tl
}

// gen creates a synthetic video with noisy content (hard to compress).
func gen(t *testing.T, tl ffbin.Tools, out string, args ...string) {
	t.Helper()
	base := []string{"-hide_banner", "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=30,noise=alls=25:allf=t+u",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000"}
	full := append(base, args...)
	full = append(full, out)
	if _, err := ffbin.Output(context.Background(), tl.FFmpeg, full...); err != nil {
		t.Fatalf("gerando %s: %v", filepath.Base(out), err)
	}
}

// packetHashes returns, per output stream index, the sequence "size,md5" of
// every packet (timestamps are ignored: they are reset in each part).
func packetHashes(t *testing.T, tl ffbin.Tools, path string) map[string][]string {
	t.Helper()
	out, err := ffbin.Output(context.Background(), tl.FFmpeg, "-hide_banner", "-v", "error", "-i", path,
		"-map", "0:V?", "-map", "0:a?", "-c", "copy", "-copyinkf", "-f", "framemd5", "-")
	if err != nil {
		t.Fatal(err)
	}
	res := map[string][]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, ",")
		if len(f) < 6 {
			t.Fatalf("framemd5 inesperado: %q", line)
		}
		stream := strings.TrimSpace(f[0])
		res[stream] = append(res[stream], strings.TrimSpace(f[4])+","+strings.TrimSpace(f[5]))
	}
	return res
}

func firstVideoPacketIsKey(t *testing.T, tl ffbin.Tools, path string) bool {
	out, err := ffbin.Output(context.Background(), tl.FFprobe, "-v", "error", "-select_streams", "v:0",
		"-read_intervals", "%+#1", "-show_entries", "packet=flags", "-of", "csv=p=0", path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.HasPrefix(strings.TrimSpace(string(out)), "K")
}

// assertLossless checks sizes and bit-exact packet continuity.
func assertLossless(t *testing.T, tl ffbin.Tools, src string, res *Result, limit int64, video bool) {
	t.Helper()
	if len(res.Files) < 2 {
		t.Fatalf("esperava várias partes, obtive %d", len(res.Files))
	}
	want := packetHashes(t, tl, src)
	got := map[string][]string{}
	for _, f := range res.Files {
		st, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if st.Size() > limit {
			t.Fatalf("%s tem %d bytes > limite %d", filepath.Base(f), st.Size(), limit)
		}
		if video && !firstVideoPacketIsKey(t, tl, f) {
			t.Fatalf("%s não começa em keyframe", filepath.Base(f))
		}
		for s, h := range packetHashes(t, tl, f) {
			got[s] = append(got[s], h...)
		}
	}
	for s, w := range want {
		g := got[s]
		if len(g) != len(w) {
			t.Fatalf("stream %s: original %d pacotes, partes %d", s, len(w), len(g))
		}
		for i := range w {
			if w[i] != g[i] {
				t.Fatalf("stream %s: pacote %d difere (original %s, partes %s)", s, i, w[i], g[i])
			}
		}
	}
	if !res.Data.IntegrityOK() {
		t.Fatal("relatório indica falha de integridade")
	}
	t.Logf("%s: %d partes, pacotes idênticos ao original", filepath.Base(src), len(res.Files))
}

func TestIntegrationSplitFormats(t *testing.T) {
	tl := tools(t)
	dir := t.TempDir()
	cases := []struct {
		name  string
		file  string
		args  []string
		limit int64
		video bool
	}{
		{"mp4_h264_aac_gop2s_bframes", "a.mp4", []string{"-t", "40", "-c:v", "libx264", "-preset", "veryfast", "-g", "60", "-keyint_min", "60", "-sc_threshold", "0", "-bf", "2", "-b:v", "2M", "-maxrate", "2M", "-bufsize", "2M", "-c:a", "aac", "-b:a", "128k", "-shortest"}, 2_000_000, true},
		{"mkv_h264_aac", "b.mkv", []string{"-t", "40", "-c:v", "libx264", "-preset", "veryfast", "-g", "30", "-b:v", "2M", "-maxrate", "2M", "-bufsize", "2M", "-c:a", "aac", "-shortest"}, 2_000_000, true},
		{"mp4_long_gop_10s", "c.mp4", []string{"-t", "60", "-c:v", "libx264", "-preset", "veryfast", "-g", "300", "-keyint_min", "300", "-sc_threshold", "0", "-b:v", "1M", "-maxrate", "1M", "-bufsize", "1M", "-c:a", "aac", "-shortest"}, 3_000_000, true},
		{"mp4_no_audio", "d.mp4", []string{"-t", "30", "-map", "0:v", "-c:v", "libx264", "-preset", "veryfast", "-g", "30", "-b:v", "2M", "-maxrate", "2M", "-bufsize", "2M"}, 1_500_000, true},
		{"mov_h264_pcm", "e.mov", []string{"-t", "30", "-c:v", "libx264", "-preset", "veryfast", "-g", "30", "-b:v", "2M", "-maxrate", "2M", "-bufsize", "2M", "-c:a", "pcm_s16le", "-shortest"}, 2_000_000, true},
		{"ts_h264_aac", "f.ts", []string{"-t", "30", "-c:v", "libx264", "-preset", "veryfast", "-g", "30", "-b:v", "2M", "-maxrate", "2M", "-bufsize", "2M", "-c:a", "aac", "-shortest"}, 2_000_000, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := filepath.Join(dir, c.file)
			gen(t, tl, src, c.args...)
			out := filepath.Join(dir, "out_"+c.name)
			os.MkdirAll(out, 0o755)
			res, err := Split(context.Background(), tl, src, out, Options{Limit: c.limit, Report: true, AppVersion: "test"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			assertLossless(t, tl, src, res, c.limit, c.video)
			if _, err := os.Stat(res.ReportPath); err != nil {
				t.Fatal("relatório ausente")
			}
			// sha256 file lists every part.
			sums, _ := os.ReadFile(res.ChecksumPath)
			if n := strings.Count(string(sums), "\n"); n != len(res.Files) {
				t.Fatalf(".sha256 com %d linhas, %d partes", n, len(res.Files))
			}
			// No leftovers from the temporary folder.
			entries, _ := os.ReadDir(out)
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".splitvideo-tmp-") {
					t.Fatalf("pasta temporária não removida: %s", e.Name())
				}
			}
			// Second run without overwrite must refuse; with overwrite must succeed.
			_, err = Split(context.Background(), tl, src, out, Options{Limit: c.limit, Report: true}, nil)
			var oe *OutputExistsError
			if !errors.As(err, &oe) {
				t.Fatalf("esperava OutputExistsError, obtive %v", err)
			}
			if _, err := Split(context.Background(), tl, src, out, Options{Limit: c.limit, Report: true, Overwrite: true}, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestIntegrationFitsWithoutSplit(t *testing.T) {
	tl := tools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "small.mp4")
	gen(t, tl, src, "-t", "3", "-c:v", "libx264", "-preset", "veryfast", "-b:v", "500k", "-c:a", "aac", "-shortest")
	res, err := Split(context.Background(), tl, src, dir, Options{Limit: 50_000_000, Report: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 || !res.Data.NoSplitNeeded || filepath.Base(res.Files[0]) != "small_parte01de01.mp4" {
		t.Fatalf("resultado inesperado: %+v", res.Files)
	}
	if res.Data.Parts[0].SHA256 != res.Data.SourceSHA256 {
		t.Fatal("cópia deveria ser idêntica ao original")
	}
}

func TestIntegrationGOPTooLargeThenConvert(t *testing.T) {
	tl := tools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "longgop.mp4")
	// 20s GOP at 3 Mbit/s ≈ 7.5 MB between keyframes; limit 2 MB.
	gen(t, tl, src, "-t", "40", "-c:v", "libx264", "-preset", "veryfast", "-g", "600", "-keyint_min", "600", "-sc_threshold", "0", "-b:v", "3M", "-maxrate", "3M", "-bufsize", "3M", "-c:a", "aac", "-shortest")
	_, err := Split(context.Background(), tl, src, dir, Options{Limit: 2_000_000}, nil)
	var g *GOPTooLargeError
	if !errors.As(err, &g) {
		t.Fatalf("esperava GOPTooLargeError, obtive %v", err)
	}
	res, err := Split(context.Background(), tl, src, dir, Options{Limit: 2_000_000, Convert: true, Report: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) < 2 || !res.Data.IntegrityOK() {
		t.Fatalf("conversão + divisão falhou: %d partes", len(res.Files))
	}
	for _, f := range res.Files {
		if !strings.HasSuffix(f, ".mp4") {
			t.Fatalf("parte convertida sem extensão mp4: %s", f)
		}
	}
}

func TestIntegrationHEVCOpenGOPIsNotCutUnsafely(t *testing.T) {
	tl := tools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "hevc_open.mp4")
	gen(t, tl, src, "-t", "20", "-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "open-gop=1:keyint=60:min-keyint=60:scenecut=0:bframes=3:log-level=error", "-b:v", "2M", "-tag:v", "hvc1", "-c:a", "aac", "-shortest")
	res, err := Split(context.Background(), tl, src, dir, Options{Limit: 1_500_000}, nil)
	var g *GOPTooLargeError
	if errors.As(err, &g) {
		t.Logf("open GOP sem ponto seguro: %v (comportamento correto)", err)
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	// If some keyframes were safe (IDR), the result must still be lossless.
	assertLossless(t, tl, src, res, 1_500_000, true)
}

func TestIntegrationCancel(t *testing.T) {
	tl := tools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "c.mp4")
	gen(t, tl, src, "-t", "20", "-c:v", "libx264", "-preset", "veryfast", "-g", "30", "-b:v", "2M", "-c:a", "aac", "-shortest")
	ctx, cancel := context.WithCancel(context.Background())
	_, err := Split(ctx, tl, src, dir, Options{Limit: 1_000_000, Convert: true}, func(p Progress) {
		if p.Stage == StageConvert && p.Fraction > 0.2 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("esperava cancelamento, obtive %v", err)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 1 {
		t.Fatalf("cancelamento deixou arquivos: %s", fmt.Sprint(names))
	}
}
