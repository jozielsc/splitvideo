// Package ui is the Fyne desktop interface (pt-BR).
package ui

import (
	"context"
	_ "embed"
	"fmt"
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

const (
	prefSourceDir = "lastSourceDir"
	prefDestDir   = "lastDestDir"
	prefSizeMB    = "lastSizeMB"
	prefConvert   = "convert"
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

	dest     *widget.Entry
	size     *widget.Entry
	convert  *widget.Check
	report   *widget.Check
	start    *widget.Button
	cancelB  *widget.Button
	inputs   []fyne.Disableable
	overall  *widget.ProgressBar
	current  *widget.ProgressBar
	status   *widget.Label
	empty    *widget.Label
	running  bool
	cancelFn context.CancelFunc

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
	u.win.Resize(fyne.NewSize(780, 640))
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
		dialog.ShowConfirm("Processamento em andamento", "Cancelar a divisão em andamento e sair?\nNenhum arquivo parcial será mantido.", func(ok bool) {
			if ok {
				u.cancelFn()
				u.win.Close()
			}
		}, u.win)
	})
	// Extract ffmpeg in the background on first run so the first job starts fast.
	go func() { _, _ = u.resolveTools() }()
	return u
}

func (u *UI) build() fyne.CanvasObject {
	p := u.app.Preferences()

	// --- Sources ---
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
	u.empty = widget.NewLabelWithStyle("Adicione vídeos pelos botões abaixo ou arraste arquivos para esta janela.",
		fyne.TextAlignCenter, fyne.TextStyle{Italic: true})
	u.empty.Wrapping = fyne.TextWrapWord

	addFile := widget.NewButtonWithIcon("Adicionar vídeo…", theme.ContentAddIcon(), u.pickFile)
	addDir := widget.NewButtonWithIcon("Adicionar pasta…", theme.FolderOpenIcon(), u.pickSourceDir)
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
	sourceBox := container.NewBorder(nil,
		container.NewHBox(addFile, addDir, remove, clear), nil, nil,
		container.NewStack(u.empty, u.list))

	// --- Destination ---
	u.dest = widget.NewEntry()
	u.dest.SetPlaceHolder("Pasta onde as partes serão salvas")
	u.dest.SetText(p.StringWithFallback(prefDestDir, ""))
	pickDest := widget.NewButtonWithIcon("Escolher…", theme.FolderOpenIcon(), u.pickDestDir)

	// --- Size ---
	u.size = widget.NewEntry()
	u.size.SetText(p.StringWithFallback(prefSizeMB, "25"))
	u.size.Validator = func(s string) error { _, err := ParseMB(s); return err }
	sizeRow := container.NewHBox()
	var presetButtons []fyne.Disableable
	for _, mb := range presets {
		b := widget.NewButton(fmt.Sprintf("%d MB", mb), func() { u.size.SetText(strconv.Itoa(mb)) })
		sizeRow.Add(b)
		presetButtons = append(presetButtons, b)
	}
	sizeLine := container.NewBorder(nil, nil, nil, sizeRow, u.size)

	// --- Options ---
	u.convert = widget.NewCheck("Converter para MP4 (H.264/AAC)", nil)
	u.convert.SetChecked(p.BoolWithFallback(prefConvert, false))
	convertHelp := widget.NewLabel("Use se o sistema do tribunal recusar o formato do vídeo, ou se o app avisar que um trecho\n" +
		"entre keyframes é maior que o limite. É mais lento e recodifica o vídeo.")
	convertHelp.Importance = widget.LowImportance
	u.report = widget.NewCheck("Gerar relatório com SHA-256 (recomendado)", nil)
	u.report.SetChecked(p.BoolWithFallback(prefReport, true))

	form := widget.NewForm(
		widget.NewFormItem("Destino", container.NewBorder(nil, nil, nil, pickDest, u.dest)),
		widget.NewFormItem("Tamanho máximo\npor parte (MB)", sizeLine),
		widget.NewFormItem("Opções", container.NewVBox(u.convert, convertHelp, u.report)),
	)

	// --- Actions and progress ---
	u.start = widget.NewButtonWithIcon("Dividir", theme.MediaPlayIcon(), u.startJobs)
	u.start.Importance = widget.HighImportance
	u.cancelB = widget.NewButtonWithIcon("Cancelar", theme.CancelIcon(), u.askCancel)
	u.cancelB.Disable()
	about := widget.NewButtonWithIcon("Sobre", theme.InfoIcon(), u.showAbout)
	u.overall = widget.NewProgressBar()
	u.current = widget.NewProgressBar()
	u.status = widget.NewLabel("Pronto.")
	u.status.Truncation = fyne.TextTruncateEllipsis

	u.inputs = append([]fyne.Disableable{addFile, addDir, remove, clear, u.dest, pickDest, u.size, u.convert, u.report, u.start}, presetButtons...)

	progress := widget.NewForm(
		widget.NewFormItem("Arquivo atual", u.current),
		widget.NewFormItem("Total", u.overall),
	)
	bottom := container.NewVBox(
		widget.NewSeparator(),
		form,
		widget.NewSeparator(),
		progress,
		u.status,
		container.NewBorder(nil, nil, about, container.NewHBox(u.cancelB, u.start)),
	)
	title := widget.NewLabelWithStyle("Vídeos de origem", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	u.refreshSources()
	return container.NewPadded(container.NewBorder(title, bottom, nil, nil, sourceBox))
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
	d.SetTitleText("Adicionar todos os vídeos de uma pasta")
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
	d.SetTitleText("Pasta de destino")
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
	ff := "não encontrado"
	if t, err := u.resolveTools(); err == nil {
		ff = t.Version
		if ff == "" {
			ff = "do sistema (" + t.FFmpeg + ")"
		}
	}
	src := ""
	if m, err := ffbin.EmbeddedManifest(); err == nil {
		src = m.Source
	}
	text := fmt.Sprintf("**SplitVideo %s**\n\nDivide vídeos em partes de tamanho máximo, sem recodificar e sem perder nenhum trecho: "+
		"cada parte termina no último keyframe que cabe no limite e a próxima começa exatamente ali.\n\n"+
		"ffmpeg embutido: %s\n\nEste programa usa o FFmpeg (https://ffmpeg.org), licenciado sob a GNU GPL versão 3. "+
		"O código-fonte do build usado está disponível em %s e em https://github.com/BtbN/FFmpeg-Builds.", u.version, ff, src)
	rt := widget.NewRichTextFromMarkdown(text)
	rt.Wrapping = fyne.TextWrapWord
	d := dialog.NewCustom("Sobre", "Fechar", container.NewVScroll(rt), u.win)
	d.Resize(fyne.NewSize(560, 360))
	d.Show()
}

// ParseMB parses a size in MB ("25", "25,5", "25.5") and returns bytes (MB = 10^6).
func ParseMB(s string) (int64, error) {
	s = strings.TrimSpace(strings.Replace(s, ",", ".", 1))
	s = strings.TrimSuffix(strings.TrimSuffix(strings.ToUpper(s), "MB"), " ")
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, fmt.Errorf("informe um número em MB, por exemplo 25")
	}
	if v < 1 {
		return 0, fmt.Errorf("o mínimo é 1 MB")
	}
	if v > 1_000_000 {
		return 0, fmt.Errorf("valor muito grande")
	}
	return int64(v * 1e6), nil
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
