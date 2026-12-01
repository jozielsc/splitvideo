// Package report computes SHA-256 hashes and writes the split report
// (<base>_relatorio.txt) and checksum file (<base>.sha256).
package report

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// Part is one output file in the report. Times are seconds relative to the
// beginning of the original video.
type Part struct {
	Name   string
	Start  float64
	End    float64
	Size   int64
	SHA256 string
}

// StreamCheck compares packet counts of one stream.
type StreamCheck struct {
	Type     string // "vídeo" / "áudio"
	Codec    string
	Original int64
	Parts    int64
}

// Data is everything the report shows.
type Data struct {
	Generated      time.Time
	AppVersion     string
	FFmpegVersion  string
	SourcePath     string
	SourceSize     int64
	SourceSHA256   string
	SourceDuration float64
	Limit          int64
	Converted      bool
	NoSplitNeeded  bool
	Parts          []Part
	Streams        []StreamCheck
	DurationParts  float64
	Warnings       []string
}

// IntegrityOK reports whether every stream has the same packet count in the
// original and in the sum of the parts.
func (d Data) IntegrityOK() bool {
	for _, s := range d.Streams {
		if s.Original != s.Parts {
			return false
		}
	}
	return true
}

// HashFile returns the hex SHA-256 of a file. onProgress (optional) receives
// the number of bytes read so far.
func HashFile(ctx context.Context, path string, onProgress func(done int64)) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	var done int64
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			done += int64(n)
			if onProgress != nil {
				onProgress(done)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// WriteSHA256 writes the checksum file in sha256sum format, so it can be
// checked with "sha256sum -c" from the destination folder.
func WriteSHA256(w io.Writer, d Data) error {
	for _, p := range d.Parts {
		if _, err := fmt.Fprintf(w, "%s  %s\n", p.SHA256, p.Name); err != nil {
			return err
		}
	}
	return nil
}

// WriteText writes the human readable report in Portuguese.
func WriteText(w io.Writer, d Data, checksumName string) error {
	var b strings.Builder
	line := strings.Repeat("=", 72)
	fmt.Fprintf(&b, "%s\nRELATÓRIO DE DIVISÃO DE VÍDEO — SplitVideo %s\n%s\n\n", line, d.AppVersion, line)
	fmt.Fprintf(&b, "Gerado em:        %s\n", d.Generated.Format("02/01/2006 15:04:05 (MST)"))
	if d.FFmpegVersion != "" {
		fmt.Fprintf(&b, "ffmpeg:           %s\n", d.FFmpegVersion)
	}
	fmt.Fprintf(&b, "\nARQUIVO ORIGINAL\n")
	fmt.Fprintf(&b, "  Caminho:        %s\n", d.SourcePath)
	fmt.Fprintf(&b, "  Tamanho:        %s\n", Bytes(d.SourceSize))
	fmt.Fprintf(&b, "  Duração:        %s\n", Clock(d.SourceDuration))
	fmt.Fprintf(&b, "  SHA-256:        %s\n", d.SourceSHA256)

	fmt.Fprintf(&b, "\nPARÂMETROS\n")
	fmt.Fprintf(&b, "  Tamanho máximo: %s por parte (1 MB = 1.000.000 bytes)\n", Bytes(d.Limit))
	if d.Converted {
		fmt.Fprintf(&b, "  Modo:           convertido para MP4 (H.264/AAC) e dividido em keyframes\n")
	} else {
		fmt.Fprintf(&b, "  Modo:           cópia sem recodificar, corte exato em keyframes\n")
	}

	fmt.Fprintf(&b, "\nPARTES (%d)\n", len(d.Parts))
	if d.NoSplitNeeded {
		fmt.Fprintf(&b, "  O arquivo já estava dentro do limite: não precisou dividir (cópia idêntica ao original).\n")
	}
	for i, p := range d.Parts {
		fmt.Fprintf(&b, "  %d) %s\n", i+1, p.Name)
		fmt.Fprintf(&b, "     Trecho:  %s → %s (duração %s)\n", Clock(p.Start), Clock(p.End), Clock(p.End-p.Start))
		fmt.Fprintf(&b, "     Tamanho: %s\n", Bytes(p.Size))
		fmt.Fprintf(&b, "     SHA-256: %s\n", p.SHA256)
	}

	if len(d.Streams) > 0 {
		fmt.Fprintf(&b, "\nVERIFICAÇÃO DE INTEGRIDADE\n")
		for _, s := range d.Streams {
			mark := "OK"
			if s.Original != s.Parts {
				mark = "DIVERGENTE"
			}
			fmt.Fprintf(&b, "  Pacotes de %s (%s): original %s = soma das partes %s  [%s]\n",
				s.Type, s.Codec, Int(s.Original), Int(s.Parts), mark)
		}
		fmt.Fprintf(&b, "  Duração: original %s, soma das partes %s\n", Clock(d.SourceDuration), Clock(d.DurationParts))
		if d.IntegrityOK() {
			if d.Converted {
				fmt.Fprintf(&b, "  Resultado: todo o conteúdo do vídeo convertido está nas partes, sem lacunas nem repetições.\n")
			} else {
				fmt.Fprintf(&b, "  Resultado: todo o conteúdo do original está nas partes, sem lacunas nem repetições.\n")
			}
		} else {
			fmt.Fprintf(&b, "  Resultado: FALHA — as contagens não conferem.\n")
		}
	}
	if len(d.Warnings) > 0 {
		fmt.Fprintf(&b, "\nAVISOS\n")
		for _, wmsg := range d.Warnings {
			fmt.Fprintf(&b, "  - %s\n", wmsg)
		}
	}
	fmt.Fprintf(&b, "\nCOMO CONFERIR\n")
	fmt.Fprintf(&b, "  Na pasta das partes, execute:  sha256sum -c \"%s\"\n", checksumName)
	fmt.Fprintf(&b, "  As partes devem ser reproduzidas em ordem; juntas formam o vídeo completo.\n")
	_, err := io.WriteString(w, b.String())
	return err
}

// Clock formats seconds as hh:mm:ss.mmm.
func Clock(sec float64) string {
	if math.IsNaN(sec) || sec < 0 {
		sec = 0
	}
	ms := int64(math.Round(sec * 1000))
	h := ms / 3_600_000
	m := ms / 60_000 % 60
	s := ms / 1000 % 60
	return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, s, ms%1000)
}

// Int formats an integer with '.' thousands separators (pt-BR).
func Int(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var out []byte
	for i := range len(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, s[i])
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

// Bytes formats a size as "24,87 MB (24.871.552 bytes)" with MB = 10^6 bytes.
func Bytes(n int64) string {
	return fmt.Sprintf("%s MB (%s bytes)", MB(n), Int(n))
}

// MB formats bytes as megabytes (10^6) with two decimals and a comma.
func MB(n int64) string {
	return strings.Replace(fmt.Sprintf("%.2f", float64(n)/1e6), ".", ",", 1)
}
