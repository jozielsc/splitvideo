package ui

import (
	"context"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/software"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"splitvideo/internal/splitter"
)

func TestParseMB(t *testing.T) {
	ok := map[string]int64{"25": 25_000_000, " 100 ": 100_000_000, "1": 1_000_000, "999999": 999_999_000_000}
	for in, want := range ok {
		got, err := ParseMB(in)
		if err != nil || got != want {
			t.Errorf("ParseMB(%q)=%d,%v want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "abc", "25,5", "10.5", "-3", "0", "+5", "25MB", "1e3", "1234567"} {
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

func newUI(t *testing.T) (*UI, fyne.App) {
	fakeTools(t)
	a := test.NewTempApp(t)
	return New(a, "test"), a
}

func TestSizeEntryAcceptsOnlyDigits(t *testing.T) {
	u, a := newUI(t)
	u.size.SetText("")
	test.Type(u.size, "2a5,-.x0")
	if u.size.Text != "250" {
		t.Fatalf("campo aceitou não-dígitos: %q", u.size.Text)
	}
	test.Type(u.size, "1234")
	if len(u.size.Text) > maxSizeDigits {
		t.Fatalf("campo passou de %d dígitos: %q", maxSizeDigits, u.size.Text)
	}
	// Paste: digits are accepted, anything else is ignored.
	u.size.SetText("")
	a.Clipboard().SetContent("12,5")
	u.size.TypedShortcut(&fyne.ShortcutPaste{Clipboard: a.Clipboard()})
	if u.size.Text != "" {
		t.Fatalf("colar texto inválido alterou o campo: %q", u.size.Text)
	}
	a.Clipboard().SetContent("40")
	u.size.TypedShortcut(&fyne.ShortcutPaste{Clipboard: a.Clipboard()})
	if u.size.Text != "40" {
		t.Fatalf("colar número falhou: %q", u.size.Text)
	}
}

func TestPresetHighlight(t *testing.T) {
	u, _ := newUI(t)
	check := func(sel int) {
		t.Helper()
		for mb, b := range u.presetBtns {
			high := b.Importance == widget.HighImportance
			if high != (mb == sel) {
				t.Fatalf("tamanho %q: botão %d MB destacado=%v", u.size.Text, mb, high)
			}
		}
	}
	check(25) // default
	test.Tap(u.presetBtns[50])
	if u.size.Text != "50" {
		t.Fatalf("atalho não preencheu o campo: %q", u.size.Text)
	}
	check(50)
	u.size.SetText("37") // custom value: no preset highlighted
	check(0)
	u.size.SetText("100")
	check(100)
}

func TestAddSources(t *testing.T) {
	u, _ := newUI(t)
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
	u, _ := newUI(t)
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
	u.size.SetText("0")
	u.startJobs()
	if u.running {
		t.Fatal("iniciou com tamanho inválido")
	}
}

func TestPreferences(t *testing.T) {
	fakeTools(t)
	a := test.NewTempApp(t)
	a.Preferences().SetString(prefSizeMB, "50")
	a.Preferences().SetString(prefDestDir, "/tmp/x")
	a.Preferences().SetBool("convert", true) // value saved by older versions
	u := New(a, "test")
	if u.size.Text != "50" || u.dest.Text != "/tmp/x" || !u.report.Checked {
		t.Fatalf("preferências não restauradas: %q %q %v", u.size.Text, u.dest.Text, u.report.Checked)
	}
	if u.convert.Checked {
		t.Fatal("'Converter para MP4' deve começar desmarcado")
	}
	// An invalid saved size (older versions accepted decimals) falls back to the default.
	a.Preferences().SetString(prefSizeMB, "25,5")
	if u2 := New(a, "test"); u2.size.Text != defaultSizeMB {
		t.Fatalf("tamanho salvo inválido não foi descartado: %q", u2.size.Text)
	}
}

func TestFriendlyError(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{&splitter.GOPTooLargeError{At: 12, Bytes: 9, Budget: 1}, "não pode ser dividido em partes de 25 MB sem converter para MP4"},
		{fmt.Errorf("%w (ffprobe falhou: exit status 1\ndetalhes técnicos)", splitter.ErrUnreadable), "o arquivo não parece ser um vídeo"},
		{context.Canceled, "cancelado"},
		{errors.New("espaço insuficiente no destino\nlinha técnica"), "espaço insuficiente no destino"},
	}
	for _, c := range cases {
		if got := friendlyError(c.err, 25_000_000); got != c.want {
			t.Errorf("friendlyError(%v)=%q want %q", c.err, got, c.want)
		}
	}
}

// TestScreenshot renders the main window and the "Sobre" content to PNG
// files when SPLITVIDEO_SCREENSHOT_DIR is set (visual review without a display).
func TestScreenshot(t *testing.T) {
	dir := os.Getenv("SPLITVIDEO_SCREENSHOT_DIR")
	if dir == "" {
		t.Skip("defina SPLITVIDEO_SCREENSHOT_DIR para gerar capturas")
	}
	u, a := newUI(t)
	a.Settings().SetTheme(theme.DefaultTheme())
	f := filepath.Join(t.TempDir(), "Audiência 2026 (sala 3).mp4")
	os.WriteFile(f, make([]byte, 70_575_265/1000), 0o644)
	u.addPaths([]string{f}, false)
	u.dest.SetText("/home/usuario/Documentos/Partes")
	test.Tap(u.presetBtns[10])

	save := func(name string) {
		img := software.RenderCanvas(u.win.Canvas(), theme.DefaultTheme())
		out, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		if err := png.Encode(out, img); err != nil {
			t.Fatal(err)
		}
	}
	save("principal.png")
	u.progress.Show()
	u.progress.SetValue(0.42)
	u.status.SetText("Dividindo: Audiência 2026 (sala 3).mp4…")
	save("dividindo.png")
	u.showAbout()
	save("sobre.png")
}
