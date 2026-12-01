// Command splitvideo divides videos into parts no larger than a given size,
// without re-encoding and without losing any content.
//
//	splitvideo                                  abre a interface gráfica
//	splitvideo --cli -o DESTINO -s 25 VIDEO...  modo linha de comando
//	splitvideo --version
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"splitvideo/internal/ffbin"
	"splitvideo/internal/report"
	"splitvideo/internal/splitter"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	cli := flag.Bool("cli", false, "modo linha de comando (sem interface gráfica)")
	out := flag.String("o", "", "pasta de destino (modo --cli)")
	size := flag.Float64("s", 25, "tamanho máximo por parte em MB (1 MB = 1.000.000 bytes)")
	convert := flag.Bool("convert", false, "converter para MP4 (H.264/AAC) antes de dividir")
	noReport := flag.Bool("no-report", false, "não gerar relatório/SHA-256")
	overwrite := flag.Bool("overwrite", false, "substituir partes de uma divisão anterior")
	showVersion := flag.Bool("version", false, "mostrar versão")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "SplitVideo %s — divide vídeos por tamanho sem perder conteúdo\n\n", version)
		fmt.Fprintf(os.Stderr, "Uso:\n  splitvideo                         (interface gráfica)\n  splitvideo --cli -o DESTINO [-s MB] [--convert] VIDEO...\n\nOpções:\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if *showVersion {
		fmt.Printf("SplitVideo %s\n", version)
		if t, err := ffbin.Resolve(); err == nil {
			fmt.Printf("ffmpeg: %s (%s) %s\n", t.Version, t.Origin, t.FFmpeg)
		} else {
			fmt.Printf("ffmpeg: %v\n", err)
		}
		return
	}
	if !*cli {
		if err := runGUI(version); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *out == "" || flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	opt := splitter.Options{Limit: int64(*size * 1e6), Convert: *convert, Report: !*noReport, Overwrite: *overwrite, AppVersion: version}
	os.Exit(runCLI(*out, flag.Args(), opt))
}

func runCLI(dest string, srcs []string, opt splitter.Options) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	tools, err := ffbin.Resolve()
	if err != nil {
		fmt.Fprintln(os.Stderr, "erro:", err)
		return 1
	}
	failed := 0
	for _, src := range srcs {
		name := filepath.Base(src)
		last := ""
		res, err := splitter.Split(ctx, tools, src, dest, opt, func(p splitter.Progress) {
			line := fmt.Sprintf("%s: %s %3.0f%%", name, p.Stage, p.Fraction*100)
			if line != last {
				fmt.Fprintf(os.Stderr, "\r%-80s", line)
				last = line
			}
		})
		fmt.Fprintln(os.Stderr)
		if err != nil {
			var gop *splitter.GOPTooLargeError
			if errors.As(err, &gop) {
				err = fmt.Errorf("%w\n  dica: use --convert para converter para MP4 e então dividir", err)
			}
			fmt.Fprintf(os.Stderr, "erro em %s: %v\n", name, err)
			failed++
			if ctx.Err() != nil {
				break
			}
			continue
		}
		for _, f := range res.Files {
			st, _ := os.Stat(f)
			fmt.Printf("%s\t%s MB\n", f, report.MB(st.Size()))
		}
		if res.ReportPath != "" {
			fmt.Printf("relatório: %s\n", res.ReportPath)
		}
	}
	if failed > 0 {
		return 1
	}
	return 0
}
