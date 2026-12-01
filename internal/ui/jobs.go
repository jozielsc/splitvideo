package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"splitvideo/internal/splitter"
)

type outcome struct {
	src   string
	res   *splitter.Result
	err   error
	taken time.Duration
}

func (u *UI) startJobs() {
	if u.running {
		return
	}
	if len(u.sources) == 0 {
		dialog.ShowInformation("Nenhum vídeo", "Adicione pelo menos um vídeo.", u.win)
		return
	}
	dest := strings.TrimSpace(u.dest.Text)
	if st, err := os.Stat(dest); dest == "" || err != nil || !st.IsDir() {
		dialog.ShowInformation("Pasta", "Escolha a pasta onde as partes serão salvas.", u.win)
		return
	}
	limit, err := ParseMB(u.size.Text)
	if err != nil {
		dialog.ShowInformation("Tamanho máximo", "Informe o tamanho máximo em MB (número inteiro, mínimo 1).", u.win)
		return
	}
	p := u.app.Preferences()
	p.SetString(prefDestDir, dest)
	p.SetString(prefSizeMB, strings.TrimSpace(u.size.Text))
	p.SetBool(prefReport, u.report.Checked)

	opt := splitter.Options{Limit: limit, Convert: u.convert.Checked, Report: u.report.Checked, AppVersion: u.version}
	srcs := make([]*source, len(u.sources))
	copy(srcs, u.sources)
	for _, s := range srcs {
		s.status = ""
	}
	u.list.Refresh()
	u.progress.SetValue(0)
	u.progress.Show()

	ctx, cancel := context.WithCancel(context.Background())
	u.cancelFn = cancel
	u.setRunning(true)
	go u.process(ctx, srcs, dest, opt)
}

func (u *UI) setRunning(r bool) {
	u.running = r
	for _, d := range u.inputs {
		if r {
			d.Disable()
		} else {
			d.Enable()
		}
	}
	if r {
		u.cancelB.Enable()
	} else {
		u.cancelB.Disable()
	}
}

func (u *UI) askCancel() {
	if !u.running {
		return
	}
	dialog.ShowConfirm("Cancelar", "Cancelar a divisão?\nOs vídeos já concluídos são mantidos.", func(ok bool) {
		if ok && u.cancelFn != nil {
			u.cancelFn()
			u.status.SetText("Cancelando…")
		}
	}, u.win)
}

// process runs on a worker goroutine; all UI changes go through fyne.Do.
func (u *UI) process(ctx context.Context, srcs []*source, dest string, base splitter.Options) {
	defer fyne.Do(func() { u.setRunning(false); u.cancelFn = nil })
	ui := func(f func()) { fyne.Do(f) }

	ui(func() { u.status.SetText("Preparando… (só na primeira vez)") })
	tools, err := u.resolveTools()
	if err != nil {
		ui(func() { u.status.SetText(""); dialog.ShowError(err, u.win) })
		return
	}

	var outs []outcome
	n := len(srcs)
	for i, s := range srcs {
		if ctx.Err() != nil {
			break
		}
		opt := base
		started := time.Now()
		var lastStage splitter.Stage
		var lastFrac float64
		onProgress := func(p splitter.Progress) {
			if p.Stage == lastStage && p.Fraction-lastFrac < 0.003 && p.Fraction < 1 {
				return // throttle UI updates
			}
			lastStage, lastFrac = p.Stage, p.Fraction
			ui(func() {
				u.progress.SetValue((float64(i) + p.Fraction) / float64(n))
				prefix := ""
				if n > 1 {
					prefix = fmt.Sprintf("Vídeo %d de %d — ", i+1, n)
				}
				u.status.SetText(fmt.Sprintf("%s%s: %s…", prefix, p.Stage, filepath.Base(s.path)))
			})
		}
		ui(func() { s.status = "dividindo…"; u.list.Refresh() })

		var res *splitter.Result
		for {
			res, err = splitter.Split(ctx, tools, s.path, dest, opt, onProgress)
			var exists *splitter.OutputExistsError
			var gop *splitter.GOPTooLargeError
			switch {
			case errors.As(err, &exists) && !opt.Overwrite:
				if u.ask(ctx, "Vídeo já dividido",
					fmt.Sprintf("%s\njá foi dividido antes nesta pasta.\n\nSubstituir as partes anteriores?", filepath.Base(s.path))) {
					opt.Overwrite = true
					continue
				}
			case errors.As(err, &gop) && !opt.Convert:
				if u.ask(ctx, "É preciso converter",
					fmt.Sprintf("%s\nnão pode ser dividido em partes de %d MB sem antes ser convertido para MP4.\n\n"+
						"Converter e dividir? (pode demorar)", filepath.Base(s.path), base.Limit/1_000_000)) {
					opt.Convert = true
					continue
				}
			}
			break
		}
		outs = append(outs, outcome{src: s.path, res: res, err: err, taken: time.Since(started)})
		status := ""
		switch {
		case err == nil:
			status = fmt.Sprintf("✔ %d parte(s)", len(res.Files))
		case errors.Is(err, context.Canceled):
			status = "cancelado"
		default:
			status = "✘ não dividido"
		}
		ui(func() { s.status = status; u.list.Refresh() })
	}

	ui(func() {
		if ctx.Err() != nil {
			u.status.SetText("Cancelado.")
		} else {
			u.progress.SetValue(1)
			u.status.SetText("Concluído.")
		}
		u.showSummary(outs, dest)
	})
}

// ask shows a yes/no dialog from the worker goroutine and waits for the answer.
func (u *UI) ask(ctx context.Context, title, msg string) bool {
	ch := make(chan bool, 1)
	fyne.Do(func() {
		d := dialog.NewConfirm(title, msg, func(ok bool) { ch <- ok }, u.win)
		d.SetConfirmText("Sim")
		d.SetDismissText("Não")
		d.Show()
	})
	select {
	case ok := <-ch:
		return ok
	case <-ctx.Done():
		return false
	}
}

// friendlyError turns an error into a short message for the end user.
func friendlyError(err error, limit int64) string {
	var gop *splitter.GOPTooLargeError
	var exists *splitter.OutputExistsError
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelado"
	case errors.As(err, &gop):
		return fmt.Sprintf("não pode ser dividido em partes de %d MB sem converter para MP4", limit/1_000_000)
	case errors.As(err, &exists):
		return "já havia partes desse vídeo na pasta (não foram substituídas)"
	case errors.Is(err, splitter.ErrUnreadable):
		return "o arquivo não parece ser um vídeo"
	}
	msg, _, _ := strings.Cut(err.Error(), "\n")
	return msg
}

func (u *UI) showSummary(outs []outcome, dest string) {
	var b strings.Builder
	okCount, parts := 0, 0
	var limit int64
	if l, err := ParseMB(u.size.Text); err == nil {
		limit = l
	}
	for _, o := range outs {
		name := filepath.Base(o.src)
		if o.err == nil {
			okCount++
			parts += len(o.res.Files)
			extra := ""
			if o.res.Data.NoSplitNeeded {
				extra = " (já estava dentro do limite)"
			} else if o.res.Data.Converted {
				extra = " (convertido para MP4)"
			}
			fmt.Fprintf(&b, "✔ %s: %d parte(s)%s\n", name, len(o.res.Files), extra)
			continue
		}
		fmt.Fprintf(&b, "✘ %s: %s\n", name, friendlyError(o.err, limit))
	}
	if len(outs) == 0 {
		b.WriteString("Nenhum vídeo foi dividido.\n")
	}
	head := fmt.Sprintf("%d de %d vídeo(s) dividido(s) em %d parte(s).", okCount, len(outs), parts)
	text := widget.NewLabel(strings.TrimSpace(b.String()))
	text.Wrapping = fyne.TextWrapWord
	content := container.NewBorder(widget.NewLabelWithStyle(head, fyne.TextAlignLeading, fyne.TextStyle{Bold: true}), nil, nil, nil,
		container.NewVScroll(text))
	d := dialog.NewCustomConfirm("Resultado", "Abrir pasta", "Fechar", content, func(open bool) {
		if open {
			openFolder(u.app, dest)
		}
	}, u.win)
	d.Resize(fyne.NewSize(560, 320))
	d.Show()
}
