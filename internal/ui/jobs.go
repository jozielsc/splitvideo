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

	"splitvideo/internal/report"
	"splitvideo/internal/splitter"
)

type outcome struct {
	src   string
	res   *splitter.Result
	err   error
	skip  string // reason when the user chose to skip
	taken time.Duration
}

func (u *UI) startJobs() {
	if u.running {
		return
	}
	if len(u.sources) == 0 {
		dialog.ShowInformation("Nenhum vídeo", "Adicione pelo menos um vídeo de origem.", u.win)
		return
	}
	dest := strings.TrimSpace(u.dest.Text)
	if st, err := os.Stat(dest); dest == "" || err != nil || !st.IsDir() {
		dialog.ShowInformation("Pasta de destino", "Escolha uma pasta de destino existente.", u.win)
		return
	}
	limit, err := ParseMB(u.size.Text)
	if err != nil {
		dialog.ShowError(fmt.Errorf("tamanho máximo inválido: %w", err), u.win)
		return
	}
	p := u.app.Preferences()
	p.SetString(prefDestDir, dest)
	p.SetString(prefSizeMB, strings.TrimSpace(u.size.Text))
	p.SetBool(prefConvert, u.convert.Checked)
	p.SetBool(prefReport, u.report.Checked)

	opt := splitter.Options{Limit: limit, Convert: u.convert.Checked, Report: u.report.Checked, AppVersion: u.version}
	srcs := make([]*source, len(u.sources))
	copy(srcs, u.sources)
	for _, s := range srcs {
		s.status = ""
	}
	u.list.Refresh()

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
	dialog.ShowConfirm("Cancelar", "Cancelar a divisão em andamento?\nOs arquivos já concluídos são mantidos; o arquivo atual é descartado.", func(ok bool) {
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

	ui(func() {
		u.status.SetText("Preparando ffmpeg (apenas na primeira execução pode levar alguns segundos)…")
	})
	tools, err := u.resolveTools()
	if err != nil {
		ui(func() { u.status.SetText("Erro."); dialog.ShowError(err, u.win) })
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
				u.current.SetValue(p.Fraction)
				u.overall.SetValue((float64(i) + p.Fraction) / float64(n))
				u.status.SetText(fmt.Sprintf("[%d/%d] %s — %s…", i+1, n, filepath.Base(s.path), p.Stage))
			})
		}
		ui(func() { s.status = "processando…"; u.list.Refresh(); u.current.SetValue(0) })

		var res *splitter.Result
		for {
			res, err = splitter.Split(ctx, tools, s.path, dest, opt, onProgress)
			var exists *splitter.OutputExistsError
			var gop *splitter.GOPTooLargeError
			switch {
			case errors.As(err, &exists) && !opt.Overwrite:
				if u.ask(ctx, "Arquivos já existem",
					fmt.Sprintf("Já existem %d arquivo(s) de uma divisão anterior de\n%s\nna pasta de destino.\n\nSubstituir?", len(exists.Files), filepath.Base(s.path))) {
					opt.Overwrite = true
					continue
				}
			case errors.As(err, &gop) && !opt.Convert:
				if u.ask(ctx, "Não é possível dividir sem recodificar",
					fmt.Sprintf("Em %s o vídeo\n%s\ntem um trecho entre dois keyframes maior que o limite (%s MB),\n"+
						"então não dá para cortar sem perder conteúdo.\n\nConverter este vídeo para MP4 (H.264/AAC) e então dividir?",
						report.Clock(gop.At), filepath.Base(s.path), report.MB(base.Limit))) {
					opt.Convert = true
					continue
				}
			}
			break
		}
		o := outcome{src: s.path, res: res, err: err, taken: time.Since(started)}
		status := ""
		switch {
		case err == nil:
			status = fmt.Sprintf("✔ %d parte(s)", len(res.Files))
		case errors.Is(err, context.Canceled):
			status = "cancelado"
		default:
			status = "✘ erro"
		}
		outs = append(outs, o)
		ui(func() { s.status = status; u.list.Refresh() })
	}

	ui(func() {
		if ctx.Err() != nil {
			u.status.SetText("Cancelado.")
		} else {
			u.overall.SetValue(1)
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

func (u *UI) showSummary(outs []outcome, dest string) {
	var b strings.Builder
	okCount, parts := 0, 0
	for _, o := range outs {
		name := filepath.Base(o.src)
		switch {
		case o.err == nil:
			okCount++
			parts += len(o.res.Files)
			extra := ""
			if o.res.Data.NoSplitNeeded {
				extra = " (já cabia no limite: cópia idêntica)"
			} else if o.res.Data.Converted {
				extra = " (convertido para MP4)"
			}
			fmt.Fprintf(&b, "✔ %s → %d parte(s) em %s%s\n", name, len(o.res.Files), o.taken.Round(time.Second), extra)
		case errors.Is(o.err, context.Canceled):
			fmt.Fprintf(&b, "■ %s → cancelado (nada foi gravado)\n", name)
		default:
			fmt.Fprintf(&b, "✘ %s → %v\n", name, o.err)
		}
	}
	if len(outs) == 0 {
		b.WriteString("Nenhum arquivo processado.\n")
	}
	head := fmt.Sprintf("%d de %d vídeo(s) dividido(s), %d parte(s) gerada(s).", okCount, len(outs), parts)
	text := widget.NewLabel(b.String())
	text.Wrapping = fyne.TextWrapWord
	content := container.NewBorder(widget.NewLabelWithStyle(head, fyne.TextAlignLeading, fyne.TextStyle{Bold: true}), nil, nil, nil,
		container.NewVScroll(text))
	d := dialog.NewCustomConfirm("Resultado", "Abrir pasta de destino", "Fechar", content, func(open bool) {
		if open {
			openFolder(u.app, dest)
		}
	}, u.win)
	d.Resize(fyne.NewSize(620, 380))
	d.Show()
}
