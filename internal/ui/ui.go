// Package ui is the Fyne desktop interface (pt-BR).
package ui

import (
	"context"
	_ "embed"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"splitvideo/internal/ffbin"
	"splitvideo/internal/probe"
	"splitvideo/internal/report"
)

// AppID identifies the app (preferences are stored under it).
const AppID = "local.splitvideo"

// Author is shown on the "Sobre" screen.
const Author = "Joziel Duzzioni Costa"

// RepoURL is the project page shown on the "Sobre" screen.
const RepoURL = "https://github.com/jozielsc/splitvideo"

//go:embed icon.svg
var iconSVG []byte

// Icon is the application icon.
var Icon = fyne.NewStaticResource("splitvideo.svg", iconSVG)

// VideoExts are the extensions offered in the file dialog and picked up when
// adding a folder.
var VideoExts = []string{".mp4", ".m4v", ".mov", ".mkv", ".webm", ".avi", ".ts", ".mts", ".m2ts",
	".flv", ".3gp", ".wmv", ".asf", ".mpg", ".mpeg", ".vob", ".mp3", ".m4a", ".wav", ".ogg", ".opus"}

// Size presets in MB.
var presets = []int{10, 25, 50, 100}

// maxSizeDigits limits the size field (up to 999999 MB).
const maxSizeDigits = 6

const defaultSizeMB = "25"

const (
	prefSourceDir = "lastSourceDir"
	prefDestDir   = "lastDestDir"
	prefSizeMB    = "lastSizeMB"
	prefReport    = "report"
)

type source struct {
	path     string
	size     int64
	duration float64 // 0 until probed
	status   string  // shown after processing
}

// UI holds the window state. Fields are only touched on the Fyne goroutine.
type UI struct {
	app     fyne.App
	win     fyne.Window
	version string

	sources []*source
	list    *widget.List
	sel     int

	dest       *widget.Entry
	size       *sizeEntry
	presetBtns map[int]*widget.Button
	convert    *widget.Check
	report     *widget.Check
	start      *widget.Button
	cancelB    *widget.Button
	inputs     []fyne.Disableable
	progress   *widget.ProgressBar
	status     *widget.Label
	empty      *widget.Label
	running    bool
	cancelFn   context.CancelFunc

	toolsOnce sync.Once
	tools     ffbin.Tools
	toolsErr  error
}

// Run starts the GUI and blocks until the window is closed.
func Run(version string) {
	a := app.NewWithID(AppID)
	a.SetIcon(Icon)
	u := New(a, version)
	u.win.ShowAndRun()
}

// New builds the main window.
func New(a fyne.App, version string) *UI {
	u := &UI{app: a, version: version, sel: -1}
	u.win = a.NewWindow("SplitVideo — Dividir vídeo por tamanho")
	u.win.SetContent(u.build())
	u.win.Resize(fyne.NewSize(760, 560))
	u.win.SetOnDropped(func(_ fyne.Position, uris []fyne.URI) {
		if u.running {
			return
		}
		var paths []string
		for _, uri := range uris {
			if uri.Scheme() == "file" {
				paths = append(paths, uri.Path())
			}
		}
		u.addPaths(paths, true)
	})
	u.win.SetCloseIntercept(func() {
		if !u.running {
			u.win.Close()
			return
		}
		dialog.ShowConfirm("Divisão em andamento", "Cancelar a divisão e sair?", func(ok bool) {
			if ok {
				u.cancelFn()
				u.win.Close()
			}
		}, u.win)
	})
	// Prepare ffmpeg in the background on first run so the first job starts fast.
	go func() { _, _ = u.resolveTools() }()
	return u
}

func (u *UI) build() fyne.CanvasObject {
	p := u.app.Preferences()

	// --- Videos ---
	u.list = widget.NewList(
		func() int { return len(u.sources) },
		func() fyne.CanvasObject {
			name := widget.NewLabel("nome do arquivo")
			name.Truncation = fyne.TextTruncateEllipsis
			info := widget.NewLabel("")
			return container.NewBorder(nil, nil, widget.NewIcon(theme.FileVideoIcon()), info, name)
		},
		func(id widget.ListItemID, o fyne.CanvasObject) {
			if id >= len(u.sources) {
				return
			}
			s := u.sources[id]
			c := o.(*fyne.Container)
			c.Objects[0].(*widget.Label).SetText(filepath.Base(s.path))
			c.Objects[2].(*widget.Label).SetText(sourceInfo(s))
		},
	)
	u.list.OnSelected = func(id widget.ListItemID) { u.sel = id }
	u.list.OnUnselected = func(widget.ListItemID) { u.sel = -1 }
	u.empty = widget.NewLabelWithStyle("Arraste vídeos para cá ou use os botões abaixo.",
		fyne.TextAlignCenter, fyne.TextStyle{Italic: true})
	u.empty.Wrapping = fyne.TextWrapWord

	addFile := widget.NewButtonWithIcon("Adicionar vídeo", theme.ContentAddIcon(), u.pickFile)
	addDir := widget.NewButtonWithIcon("Adicionar pasta", theme.FolderOpenIcon(), u.pickSourceDir)
	remove := widget.NewButtonWithIcon("Remover", theme.ContentRemoveIcon(), func() {
		if u.sel >= 0 && u.sel < len(u.sources) {
			u.sources = slices.Delete(u.sources, u.sel, u.sel+1)
			u.list.UnselectAll()
			u.refreshSources()
		}
	})
	clear := widget.NewButtonWithIcon("Limpar", theme.DeleteIcon(), func() {
		u.sources = nil
		u.list.UnselectAll()
		u.refreshSources()
	})
	videos := container.NewBorder(nil,
		container.NewHBox(addFile, addDir, remove, clear), nil, nil,
		container.NewStack(u.empty, u.list))

	// --- Destination ---
	u.dest = widget.NewEntry()
	u.dest.SetPlaceHolder("Escolha a pasta onde as partes serão salvas")
	u.dest.SetText(p.StringWithFallback(prefDestDir, ""))
	pickDest := widget.NewButtonWithIcon("Escolher", theme.FolderOpenIcon(), u.pickDestDir)

	// --- Size: whole MB only, with highlighted presets ---
	u.size = newSizeEntry()
	u.size.Validator = func(s string) error { _, err := ParseMB(s); return err }
	u.size.OnChanged = func(string) { u.updatePresets() }
	sizeRow := container.NewHBox(container.NewGridWrap(fyne.NewSize(90, u.size.MinSize().Height), u.size),
		widget.NewLabel("MB"))
	u.presetBtns = map[int]*widget.Button{}
	var presetDis []fyne.Disableable
	presetBox := container.NewHBox()
	for _, mb := range presets {
		b := widget.NewButton(strconv.Itoa(mb)+" MB", func() { u.size.SetText(strconv.Itoa(mb)) })
		u.presetBtns[mb] = b
		presetBox.Add(b)
		presetDis = append(presetDis, b)
	}
	sizeRow.Add(presetBox)
	saved := p.StringWithFallback(prefSizeMB, defaultSizeMB)
	if _, err := ParseMB(saved); err != nil {
		saved = defaultSizeMB
	}
	u.size.SetText(saved)
	u.updatePresets()

	// --- Options ---
	// "Converter" always starts unchecked: it is only needed in rare cases.
	u.convert = widget.NewCheck("Converter para MP4 (só se o sistema não aceitar o vídeo)", nil)
	u.report = widget.NewCheck("Gerar relatório de conferência", nil)
	u.report.SetChecked(p.BoolWithFallback(prefReport, true))

	form := widget.NewForm(
		widget.NewFormItem("Salvar em", container.NewBorder(nil, nil, nil, pickDest, u.dest)),
		widget.NewFormItem("Tamanho máximo", sizeRow),
		widget.NewFormItem("", container.NewVBox(u.convert, u.report)),
	)

	// --- Actions and progress ---
	u.start = widget.NewButtonWithIcon("Dividir", theme.MediaPlayIcon(), u.startJobs)
	u.start.Importance = widget.SuccessImportance
	u.cancelB = widget.NewButtonWithIcon("Cancelar", theme.CancelIcon(), u.askCancel)
	u.cancelB.Disable()
	about := widget.NewButtonWithIcon("Sobre", theme.InfoIcon(), u.showAbout)
	u.progress = widget.NewProgressBar()
	u.progress.Hide() // shown once the first job starts
	u.status = widget.NewLabel("")
	u.status.Truncation = fyne.TextTruncateEllipsis

	u.inputs = append([]fyne.Disableable{addFile, addDir, remove, clear, u.dest, pickDest, u.size, u.convert, u.report, u.start}, presetDis...)

	bottom := container.NewVBox(
		widget.NewSeparator(),
		form,
		widget.NewSeparator(),
		u.progress,
		u.status,
		container.NewBorder(nil, nil, about, container.NewHBox(u.cancelB, u.start)),
	)
	title := widget.NewLabelWithStyle("Vídeos", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	u.refreshSources()
	return container.NewPadded(container.NewBorder(title, bottom, nil, nil, videos))
}

// updatePresets highlights the preset button matching the typed size.
func (u *UI) updatePresets() {
	cur, _ := strconv.Atoi(strings.TrimSpace(u.size.Text))
	for mb, b := range u.presetBtns {
		want := widget.MediumImportance
		if mb == cur {
			want = widget.HighImportance
		}
		if b.Importance != want {
			b.Importance = want
			b.Refresh()
		}
	}
}

// sizeEntry accepts only digits (typed or pasted).
type sizeEntry struct {
	widget.Entry
}

func newSizeEntry() *sizeEntry {
	e := &sizeEntry{}
	e.ExtendBaseWidget(e)
	return e
}

func (e *sizeEntry) TypedRune(r rune) {
	if r >= '0' && r <= '9' && len(e.Text) < maxSizeDigits {
		e.Entry.TypedRune(r)
	}
}

func (e *sizeEntry) TypedShortcut(s fyne.Shortcut) {
	if paste, ok := s.(*fyne.ShortcutPaste); ok {
		if !onlyDigits(paste.Clipboard.Content()) || len(e.Text)+len(paste.Clipboard.Content()) > maxSizeDigits {
			return
		}
	}
	e.Entry.TypedShortcut(s)
}

func onlyDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func sourceInfo(s *source) string {
	parts := []string{report.MB(s.size) + " MB"}
	if s.duration > 0 {
		parts = append(parts, strings.TrimSuffix(report.Clock(s.duration), ".000"))
	}
	if s.status != "" {
		parts = append(parts, s.status)
	}
	return strings.Join(parts, " · ")
}

func (u *UI) refreshSources() {
	if len(u.sources) == 0 {
		u.empty.Show()
	} else {
		u.empty.Hide()
	}
	u.list.Refresh()
}

// addPaths adds files (and video files inside folders) to the queue.
// anyExt accepts dropped files whatever their extension.
func (u *UI) addPaths(paths []string, anyExt bool) {
	var added []*source
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if st.IsDir() {
			entries, err := os.ReadDir(p)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() && isVideo(e.Name()) {
					if s := u.addOne(filepath.Join(p, e.Name())); s != nil {
						added = append(added, s)
					}
				}
			}
			continue
		}
		if anyExt || isVideo(p) {
			if s := u.addOne(p); s != nil {
				added = append(added, s)
			}
		}
	}
	u.refreshSources()
	if len(added) > 0 {
		u.app.Preferences().SetString(prefSourceDir, filepath.Dir(added[0].path))
		go u.probeDurations(added)
	}
}

func (u *UI) addOne(path string) *source {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil
	}
	for _, s := range u.sources {
		if s.path == abs {
			return nil
		}
	}
	st, err := os.Stat(abs)
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	s := &source{path: abs, size: st.Size()}
	u.sources = append(u.sources, s)
	return s
}

// probeDurations fills in durations in the background.
func (u *UI) probeDurations(list []*source) {
	t, err := u.resolveTools()
	if err != nil {
		return
	}
	for _, s := range list {
		info, err := probe.Probe(context.Background(), t, s.path)
		fyne.Do(func() {
			if err != nil {
				s.status = "não parece ser um vídeo"
			} else {
				s.duration = info.Duration
			}
			u.list.Refresh()
		})
	}
}

func isVideo(name string) bool {
	return slices.Contains(VideoExts, strings.ToLower(filepath.Ext(name)))
}

func (u *UI) resolveTools() (ffbin.Tools, error) {
	u.toolsOnce.Do(func() { u.tools, u.toolsErr = ffbin.Resolve() })
	return u.tools, u.toolsErr
}

func (u *UI) startDir(pref string) fyne.ListableURI {
	dir := u.app.Preferences().StringWithFallback(pref, "")
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil
	}
	l, err := storage.ListerForURI(storage.NewFileURI(dir))
	if err != nil {
		return nil
	}
	return l
}

func (u *UI) pickFile() {
	d := dialog.NewFileOpen(func(r fyne.URIReadCloser, err error) {
		if err != nil || r == nil {
			return
		}
		path := r.URI().Path()
		r.Close()
		u.addPaths([]string{path}, true)
	}, u.win)
	d.SetFilter(storage.NewExtensionFileFilter(append(VideoExts, upper(VideoExts)...)))
	d.SetTitleText("Selecionar vídeo")
	d.SetConfirmText("Adicionar")
	d.SetDismissText("Cancelar")
	if l := u.startDir(prefSourceDir); l != nil {
		d.SetLocation(l)
	}
	d.Resize(fyne.NewSize(760, 520))
	d.Show()
}

func (u *UI) pickSourceDir() {
	d := dialog.NewFolderOpen(func(l fyne.ListableURI, err error) {
		if err != nil || l == nil {
			return
		}
		before := len(u.sources)
		u.addPaths([]string{l.Path()}, false)
		if len(u.sources) == before {
			dialog.ShowInformation("Nenhum vídeo", "Nenhum vídeo novo encontrado nesta pasta.", u.win)
		}
	}, u.win)
	d.SetTitleText("Adicionar os vídeos de uma pasta")
	d.SetConfirmText("Adicionar")
	d.SetDismissText("Cancelar")
	if l := u.startDir(prefSourceDir); l != nil {
		d.SetLocation(l)
	}
	d.Resize(fyne.NewSize(760, 520))
	d.Show()
}

func (u *UI) pickDestDir() {
	d := dialog.NewFolderOpen(func(l fyne.ListableURI, err error) {
		if err != nil || l == nil {
			return
		}
		u.dest.SetText(l.Path())
	}, u.win)
	d.SetTitleText("Salvar as partes em")
	d.SetConfirmText("Escolher")
	d.SetDismissText("Cancelar")
	pref := prefDestDir
	if u.dest.Text == "" {
		pref = prefSourceDir
	}
	if l := u.startDir(pref); l != nil {
		d.SetLocation(l)
	}
	d.Resize(fyne.NewSize(760, 520))
	d.Show()
}

func (u *UI) showAbout() {
	name := widget.NewLabelWithStyle("SplitVideo "+u.version, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	desc := widget.NewLabel("Divide vídeos em partes menores, sem perder nenhum trecho, " +
		"para envio a sistemas com limite de tamanho de arquivo.")
	desc.Wrapping = fyne.TextWrapWord
	author := widget.NewLabel("Autor: " + Author)
	repo, _ := url.Parse(RepoURL)
	ffmpeg, _ := url.Parse("https://ffmpeg.org")
	credits := widget.NewLabel("Utiliza o FFmpeg, distribuído sob a licença GNU GPL.")
	credits.Wrapping = fyne.TextWrapWord
	content := container.NewVBox(
		name, desc, author,
		widget.NewSeparator(),
		credits,
		container.NewHBox(widget.NewHyperlink("Página do projeto", repo), widget.NewHyperlink("ffmpeg.org", ffmpeg)),
	)
	d := dialog.NewCustom("Sobre", "Fechar", content, u.win)
	d.Resize(fyne.NewSize(460, content.MinSize().Height+120))
	d.Show()
}

// ParseMB parses a whole, positive number of MB and returns bytes (MB = 10^6).
func ParseMB(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if !onlyDigits(s) {
		return 0, errors.New("informe um número inteiro de MB, por exemplo 25")
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || len(s) > maxSizeDigits {
		return 0, errors.New("valor muito grande")
	}
	if v < 1 {
		return 0, errors.New("o mínimo é 1 MB")
	}
	return v * 1_000_000, nil
}

func upper(xs []string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = strings.ToUpper(x)
	}
	return out
}

func openFolder(a fyne.App, dir string) {
	_ = a.OpenURL(&url.URL{Scheme: "file", Path: dir})
}
