package ui

import (
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2/test"
)

func TestParseMB(t *testing.T) {
	ok := map[string]int64{"25": 25_000_000, "25,5": 25_500_000, " 10.25 ": 10_250_000, "100 MB": 100_000_000, "1": 1_000_000}
	for in, want := range ok {
		got, err := ParseMB(in)
		if err != nil || got != want {
			t.Errorf("ParseMB(%q)=%d,%v want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "abc", "0.5", "-3", "0"} {
		if _, err := ParseMB(in); err == nil {
			t.Errorf("ParseMB(%q) deveria falhar", in)
		}
	}
}

func fakeTools(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"ffmpeg", "ffprobe"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	t.Setenv("SPLITVIDEO_FFMPEG_DIR", dir)
}

func TestAddSources(t *testing.T) {
	fakeTools(t)
	a := test.NewTempApp(t)
	u := New(a, "test")
	dir := t.TempDir()
	for _, n := range []string{"a.mp4", "b.MKV", "notas.txt", "c.dav"} {
		os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644)
	}
	os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "sub", "d.mp4"), []byte("x"), 0o644)

	// Folder: only known video extensions, not recursive.
	u.addPaths([]string{dir}, false)
	if len(u.sources) != 2 {
		t.Fatalf("pasta: %d fontes, esperado 2", len(u.sources))
	}
	// Dropped file with unknown extension is accepted; duplicates are ignored.
	u.addPaths([]string{filepath.Join(dir, "c.dav"), filepath.Join(dir, "a.mp4")}, true)
	if len(u.sources) != 3 {
		t.Fatalf("drop: %d fontes, esperado 3", len(u.sources))
	}
	// Dialog-added non-video is rejected.
	u.addPaths([]string{filepath.Join(dir, "notas.txt")}, false)
	if len(u.sources) != 3 {
		t.Fatalf("txt aceito indevidamente")
	}
	if u.empty.Visible() {
		t.Fatal("mensagem de lista vazia ainda visível")
	}
}

func TestStartValidation(t *testing.T) {
	fakeTools(t)
	a := test.NewTempApp(t)
	u := New(a, "test")
	u.startJobs() // no sources: must not start
	if u.running {
		t.Fatal("iniciou sem vídeos")
	}
	f := filepath.Join(t.TempDir(), "a.mp4")
	os.WriteFile(f, []byte("x"), 0o644)
	u.addPaths([]string{f}, false)
	u.dest.SetText("/caminho/que/nao/existe")
	u.startJobs()
	if u.running {
		t.Fatal("iniciou com destino inválido")
	}
	u.dest.SetText(t.TempDir())
	u.size.SetText("0,5")
	u.startJobs()
	if u.running {
		t.Fatal("iniciou com tamanho inválido")
	}
}

func TestPreferencesRestored(t *testing.T) {
	fakeTools(t)
	a := test.NewTempApp(t)
	a.Preferences().SetString(prefSizeMB, "50")
	a.Preferences().SetString(prefDestDir, "/tmp/x")
	a.Preferences().SetBool(prefConvert, true)
	u := New(a, "test")
	if u.size.Text != "50" || u.dest.Text != "/tmp/x" || !u.convert.Checked || !u.report.Checked {
		t.Fatalf("preferências não restauradas: %q %q %v %v", u.size.Text, u.dest.Text, u.convert.Checked, u.report.Checked)
	}
}
