// Package splitter orchestrates the whole job for one source file:
// analyse → [convert] → plan → cut → verify → hash → report → deliver.
//
// Everything is produced in a hidden temporary folder inside the destination
// and only moved into place after verification passed, so a cancelled or
// failed job never leaves partial files behind.
package splitter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"splitvideo/internal/ffbin"
	"splitvideo/internal/planner"
	"splitvideo/internal/probe"
	"splitvideo/internal/report"
)

// MinLimit is the smallest accepted part size.
const MinLimit = 1_000_000

// maxAttempts bounds the cut/verify/tighten loop.
const maxAttempts = 4

// Stage names shown to the user.
type Stage string

const (
	StageAnalyze Stage = "Analisando"
	StageConvert Stage = "Convertendo para MP4"
	StageSplit   Stage = "Dividindo"
	StageCopy    Stage = "Copiando"
	StageVerify  Stage = "Verificando"
	StageHash    Stage = "Finalizando"
	StageDone    Stage = "Concluído"
)

// Progress is reported while a file is processed.
type Progress struct {
	Source   string
	Stage    Stage
	Fraction float64 // 0..1 for the whole file
}

// Options configure a job.
type Options struct {
	Limit      int64 // max bytes per part (MB = 10^6)
	Convert    bool  // re-encode to MP4 (H.264/AAC) before cutting
	Report     bool  // write <base>_relatorio.txt and <base>.sha256
	Overwrite  bool  // replace outputs of a previous run of the same file
	AppVersion string
}

// Result describes what was delivered.
type Result struct {
	Source       string
	DestDir      string
	Files        []string // absolute paths of the parts, in order
	ReportPath   string
	ChecksumPath string
	Data         report.Data
}

// OutputExistsError is returned when outputs of a previous run exist in the
// destination and Options.Overwrite is false.
type OutputExistsError struct{ Files []string }

func (e *OutputExistsError) Error() string {
	return fmt.Sprintf("já existem %d arquivo(s) de uma divisão anterior deste vídeo na pasta de destino", len(e.Files))
}

// GOPTooLargeError is re-exported for callers (errors.As).
type GOPTooLargeError = planner.GOPTooLargeError

// ErrUnreadable means the file could not be read as a video (or audio).
var ErrUnreadable = errors.New("o arquivo não parece ser um vídeo")

// Split processes one source file.
func Split(ctx context.Context, tools ffbin.Tools, src, destDir string, opt Options, onProgress func(Progress)) (*Result, error) {
	var err error
	if src, err = filepath.Abs(src); err != nil {
		return nil, err
	}
	if destDir, err = filepath.Abs(destDir); err != nil {
		return nil, err
	}
	if opt.Limit < MinLimit {
		return nil, fmt.Errorf("o tamanho máximo deve ser de pelo menos %d MB", MinLimit/1_000_000)
	}
	st, err := os.Stat(src)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s não é um arquivo", src)
	}
	if dst, err := os.Stat(destDir); err != nil || !dst.IsDir() {
		return nil, fmt.Errorf("pasta de destino inválida: %s", destDir)
	}

	j := &job{ctx: ctx, tools: tools, src: src, dest: destDir, opt: opt, srcSize: st.Size()}
	j.base = strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
	j.ext = filepath.Ext(src)
	j.prog = newTracker(src, opt.Convert, onProgress)

	existing, err := findExisting(destDir, j.base)
	if err != nil {
		return nil, err
	}
	if len(existing) > 0 && !opt.Overwrite {
		return nil, &OutputExistsError{Files: existing}
	}
	need := st.Size() + 16<<20
	if opt.Convert {
		need += st.Size()
	}
	if err := checkSpace(destDir, need); err != nil {
		return nil, err
	}

	tmp, err := os.MkdirTemp(destDir, ".splitvideo-tmp-")
	if err != nil {
		return nil, fmt.Errorf("não foi possível escrever na pasta de destino: %w", err)
	}
	defer os.RemoveAll(tmp)
	j.tmp = tmp

	res, err := j.run()
	if err != nil {
		return nil, err
	}
	// Deliver: remove outputs of a previous run, then move the new files.
	for _, f := range existing {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("removendo arquivo anterior: %w", err)
		}
	}
	moves := append([]string{}, res.Files...)
	if res.ReportPath != "" {
		moves = append(moves, res.ReportPath, res.ChecksumPath)
	}
	for i, from := range moves {
		to := filepath.Join(destDir, filepath.Base(from))
		if err := os.Rename(from, to); err != nil {
			return nil, fmt.Errorf("movendo %s: %w", filepath.Base(from), err)
		}
		switch {
		case i < len(res.Files):
			res.Files[i] = to
		case from == res.ReportPath:
			res.ReportPath = to
		default:
			res.ChecksumPath = to
		}
	}
	j.prog.set(StageDone, 1)
	return res, nil
}

type job struct {
	ctx     context.Context
	tools   ffbin.Tools
	src     string
	dest    string
	tmp     string
	base    string
	ext     string
	srcSize int64
	opt     Options
	prog    *tracker
}

func (j *job) run() (*Result, error) {
	ctx := j.ctx
	j.prog.set(StageAnalyze, 0)
	info, err := probe.Probe(ctx, j.tools, j.src)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w (%v)", ErrUnreadable, err)
	}
	if _, ok := info.RefStream(); !ok {
		return nil, fmt.Errorf("%w (sem vídeo nem áudio)", ErrUnreadable)
	}
	data := report.Data{
		Generated:      time.Now(),
		AppVersion:     j.opt.AppVersion,
		FFmpegVersion:  j.tools.Version,
		SourcePath:     j.src,
		SourceSize:     j.srcSize,
		SourceDuration: info.Duration,
		Limit:          j.opt.Limit,
		Converted:      j.opt.Convert,
	}
	for _, s := range info.Streams {
		if !s.Copied() {
			kind := map[string]string{"subtitle": "legenda", "data": "dados", "attachment": "anexo"}[s.CodecType]
			if s.AttachedPic {
				kind = "capa (imagem)"
			}
			if kind == "" {
				kind = s.CodecType
			}
			data.Warnings = append(data.Warnings, fmt.Sprintf("stream #%d (%s, %s) não foi incluído nas partes", s.Index, kind, s.CodecName))
		}
	}

	work, workInfo := j.src, info
	outExt, format := j.ext, muxerFor(j.ext)
	if j.opt.Convert {
		conv := filepath.Join(j.tmp, "convertido.mp4")
		if err := j.convert(info, conv); err != nil {
			return nil, err
		}
		if workInfo, err = probe.Probe(ctx, j.tools, conv); err != nil {
			return nil, fmt.Errorf("lendo vídeo convertido: %w", err)
		}
		work, outExt, format = conv, ".mp4", "mp4"
	} else if format == "" {
		outExt, format = ".mkv", "matroska"
		data.Warnings = append(data.Warnings, fmt.Sprintf("o formato %q não é suportado para gravação; as partes foram gravadas em MKV (sem recodificar)", j.ext))
	}
	ws, err := os.Stat(work)
	if err != nil {
		return nil, err
	}

	var parts []report.Part
	var files []string
	if ws.Size() <= j.opt.Limit {
		// Already fits: deliver a single part without cutting. An unconverted
		// copy keeps the original bytes, hence the original extension.
		if !j.opt.Convert {
			outExt = j.ext
		}
		name := partName(j.base, 1, 1, outExt)
		dst := filepath.Join(j.tmp, name)
		if j.opt.Convert {
			err = os.Rename(work, dst)
		} else {
			j.prog.set(StageCopy, 0)
			err = copyFile(ctx, work, dst, func(f float64) { j.prog.set(StageCopy, f) })
		}
		if err != nil {
			return nil, err
		}
		data.NoSplitNeeded = !j.opt.Convert
		files = []string{dst}
		parts = []report.Part{{Name: name, Start: 0, End: workInfo.Duration}}
	} else {
		files, parts, err = j.cut(work, workInfo, outExt, format, &data)
		if err != nil {
			return nil, err
		}
	}

	// Hashes.
	j.prog.set(StageHash, 0)
	total := j.srcSize
	for _, f := range files {
		if s, err := os.Stat(f); err == nil {
			total += s.Size()
		}
	}
	var done int64
	hash := func(path string) (string, error) {
		base := done
		h, err := report.HashFile(ctx, path, func(n int64) {
			done = base + n
			j.prog.set(StageHash, float64(done)/float64(max(total, 1)))
		})
		return h, err
	}
	if data.SourceSHA256, err = hash(j.src); err != nil {
		return nil, err
	}
	for i, f := range files {
		s, err := os.Stat(f)
		if err != nil {
			return nil, err
		}
		parts[i].Size = s.Size()
		if parts[i].SHA256, err = hash(f); err != nil {
			return nil, err
		}
		if s.Size() > j.opt.Limit {
			return nil, fmt.Errorf("a parte %s ficou com %s, acima do limite", parts[i].Name, report.Bytes(s.Size()))
		}
	}
	if data.NoSplitNeeded && parts[0].SHA256 != data.SourceSHA256 {
		return nil, errors.New("a cópia não ficou idêntica ao original (SHA-256 diferente)")
	}
	data.Parts = parts

	res := &Result{Source: j.src, DestDir: j.dest, Files: files, Data: data}
	if j.opt.Report {
		res.ReportPath = filepath.Join(j.tmp, j.base+"_relatorio.txt")
		res.ChecksumPath = filepath.Join(j.tmp, j.base+".sha256")
		if err := writeFile(res.ChecksumPath, func(w io.Writer) error { return report.WriteSHA256(w, data) }); err != nil {
			return nil, err
		}
		if err := writeFile(res.ReportPath, func(w io.Writer) error {
			return report.WriteText(w, data, filepath.Base(res.ChecksumPath))
		}); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// cut plans and performs the split, tightening budgets of parts that came out
// too large, then verifies the result.
func (j *job) cut(work string, info *probe.Info, outExt, format string, data *report.Data) ([]string, []report.Part, error) {
	ctx := j.ctx
	ref, _ := info.RefStream()
	copied := map[int]bool{}
	for _, s := range info.Streams {
		if s.Copied() {
			copied[s.Index] = true
		}
	}
	pkts, err := probe.ScanPackets(ctx, j.tools, work, func(i int) bool { return copied[i] }, info.Duration,
		func(f float64) { j.prog.set(StageAnalyze, f) })
	if err != nil {
		return nil, nil, fmt.Errorf("analisando pacotes: %w", err)
	}
	params := planner.DefaultParams(j.opt.Limit)
	params.Reduction = map[int]int64{}
	in := planner.Input{Packets: pkts, RefStream: ref, StartTime: info.StartTime, Duration: info.Duration}

	for attempt := 1; ; attempt++ {
		plan, err := planner.Make(in, params)
		if err != nil {
			return nil, nil, err
		}
		j.prog.set(StageSplit, 0)
		files, err := j.segment(work, info, outExt, format, plan)
		if err != nil {
			return nil, nil, err
		}
		over := false
		for k, f := range files {
			s, err := os.Stat(f)
			if err != nil {
				return nil, nil, err
			}
			if s.Size() > j.opt.Limit {
				over = true
				params.Reduction[k] += s.Size() - j.opt.Limit + j.opt.Limit/100
			}
		}
		if over {
			for _, f := range files {
				os.Remove(f)
			}
			if attempt >= maxAttempts {
				return nil, nil, errors.New("não foi possível manter as partes abaixo do limite após várias tentativas")
			}
			continue
		}
		if err := j.verify(info, pkts, files, data); err != nil {
			return nil, nil, err
		}
		parts := make([]report.Part, len(plan.Parts))
		for k, p := range plan.Parts {
			parts[k] = report.Part{Name: filepath.Base(files[k]), Start: p.StartTime - info.StartTime, End: p.EndTime - info.StartTime}
		}
		return files, parts, nil
	}
}

// segment runs ffmpeg's segment muxer with the planned cut frames.
func (j *job) segment(work string, info *probe.Info, outExt, format string, plan *planner.Plan) ([]string, error) {
	n := len(plan.Parts)
	width := max(2, len(strconv.Itoa(n)))
	pattern := fmt.Sprintf("%s_parte%%0%ddde%0*d%s", strings.ReplaceAll(j.base, "%", "%%"), width, width, n, outExt)
	refSpec := "a:0"
	hasVideo := false
	for _, s := range info.Streams {
		if s.IsVideo() {
			hasVideo = true
		}
	}
	if hasVideo {
		refSpec = "v:0"
	}
	args := []string{"-i", work, "-map", "0:V?", "-map", "0:a?", "-c", "copy", "-copyinkf",
		"-f", "segment", "-segment_format", format, "-reference_stream", refSpec,
		"-segment_start_number", "1", "-reset_timestamps", "1"}
	if len(plan.Frames) > 0 {
		fr := make([]string, len(plan.Frames))
		for i, f := range plan.Frames {
			fr[i] = strconv.Itoa(f)
		}
		args = append(args, "-segment_frames", strings.Join(fr, ","))
	}
	if format == "mp4" || format == "mov" {
		args = append(args, "-segment_format_options", "movflags=+faststart")
	}
	args = append(args, filepath.Join(j.tmp, pattern))
	if err := ffbin.RunFFmpeg(j.ctx, j.tools, args, info.Duration, func(f float64) { j.prog.set(StageSplit, f) }); err != nil {
		return nil, fmt.Errorf("dividindo: %w", err)
	}
	files := make([]string, n)
	for i := range n {
		files[i] = filepath.Join(j.tmp, partName(j.base, i+1, n, outExt))
		if _, err := os.Stat(files[i]); err != nil {
			return nil, fmt.Errorf("parte %d não foi gerada como planejado: %w", i+1, err)
		}
	}
	if extra := filepath.Join(j.tmp, partName(j.base, n+1, n, outExt)); fileExists(extra) {
		return nil, errors.New("o ffmpeg gerou mais partes que o planejado; corte abortado por segurança")
	}
	return files, nil
}

// verify proves that the parts contain exactly the packets of the source
// (per stream) and that each part starts decodable.
func (j *job) verify(info *probe.Info, pkts []probe.Packet, files []string, data *report.Data) error {
	ctx := j.ctx
	j.prog.set(StageVerify, 0)
	// Expected order of streams in the outputs: video streams, then audio.
	var order []probe.Stream
	for _, s := range info.Streams {
		if s.IsVideo() {
			order = append(order, s)
		}
	}
	for _, s := range info.Streams {
		if s.CodecType == "audio" {
			order = append(order, s)
		}
	}
	orig := map[int]int64{}
	for _, p := range pkts {
		orig[p.Stream]++
	}
	sums := make([]int64, len(order))
	var dur float64
	steps := float64(2 * len(files))
	for k, f := range files {
		all, d, err := probe.CountPackets(ctx, j.tools, f)
		if err != nil {
			return fmt.Errorf("verificando %s: %w", filepath.Base(f), err)
		}
		// Muxers may add tracks of their own (e.g. a timecode track in MOV);
		// only the copied video/audio streams are compared, in output order.
		var counts []probe.StreamCount
		for _, c := range all {
			if c.CodecType == "video" || c.CodecType == "audio" {
				counts = append(counts, c)
			}
		}
		if len(counts) != len(order) {
			return fmt.Errorf("verificando %s: %d streams, esperado %d", filepath.Base(f), len(counts), len(order))
		}
		for i, c := range counts {
			sums[i] += c.Packets
		}
		if !math.IsNaN(d) {
			dur += d
		}
		j.prog.set(StageVerify, float64(2*k+1)/steps)
		// The first seconds of each part must decode without any error.
		if err := ffbin.RunFFmpeg(ctx, j.tools, []string{"-xerror", "-t", "3", "-i", f, "-map", "0:V?", "-map", "0:a?", "-f", "null", "-"}, 0, nil); err != nil {
			return fmt.Errorf("a parte %s não decodifica corretamente no início: %w", filepath.Base(f), err)
		}
		j.prog.set(StageVerify, float64(2*k+2)/steps)
	}
	data.Streams = nil
	for i, s := range order {
		typ := "vídeo"
		if s.CodecType == "audio" {
			typ = "áudio"
		}
		data.Streams = append(data.Streams, report.StreamCheck{Type: typ, Codec: s.CodecName, Original: orig[s.Index], Parts: sums[i]})
	}
	data.DurationParts = dur
	if !data.IntegrityOK() {
		var b strings.Builder
		for _, s := range data.Streams {
			fmt.Fprintf(&b, "\n  %s (%s): original %d, partes %d", s.Type, s.Codec, s.Original, s.Parts)
		}
		return fmt.Errorf("verificação de integridade falhou: a contagem de pacotes não confere%s", b.String())
	}
	return nil
}

// convert re-encodes the source to H.264/AAC MP4 with a keyframe every 2s.
func (j *job) convert(info *probe.Info, out string) error {
	j.prog.set(StageConvert, 0)
	args := []string{"-i", j.src, "-map", "0:V:0?", "-map", "0:a?", "-sn", "-dn",
		"-c:v", "libx264", "-preset", "medium", "-crf", "23", "-pix_fmt", "yuv420p",
		"-force_key_frames", "expr:gte(t,n_forced*2)",
		"-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", out}
	if err := ffbin.RunFFmpeg(j.ctx, j.tools, args, info.Duration, func(f float64) { j.prog.set(StageConvert, f) }); err != nil {
		return fmt.Errorf("convertendo para MP4: %w", err)
	}
	return nil
}

// partName returns "<base>_parteXXdeNN<ext>".
func partName(base string, i, n int, ext string) string {
	width := max(2, len(strconv.Itoa(n)))
	return fmt.Sprintf("%s_parte%0*dde%0*d%s", base, width, i, width, n, ext)
}

var partSuffix = regexp.MustCompile(`^_parte\d+de\d+\.[^.]+$`)

// findExisting lists outputs of a previous run for base in dir.
func findExisting(dir, base string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, base) {
			continue
		}
		rest := name[len(base):]
		if partSuffix.MatchString(rest) || rest == "_relatorio.txt" || rest == ".sha256" {
			out = append(out, filepath.Join(dir, name))
		}
	}
	return out, nil
}

// muxerFor maps a file extension to an ffmpeg muxer that can hold copied streams.
func muxerFor(ext string) string {
	switch strings.ToLower(ext) {
	case ".mp4", ".m4v":
		return "mp4"
	case ".mov", ".qt":
		return "mov"
	case ".mkv":
		return "matroska"
	case ".webm":
		return "webm"
	case ".avi":
		return "avi"
	case ".ts", ".mts", ".m2ts", ".m2t":
		return "mpegts"
	case ".flv":
		return "flv"
	case ".3gp":
		return "3gp"
	case ".3g2":
		return "3g2"
	case ".wmv", ".asf":
		return "asf"
	case ".mpg", ".mpeg", ".vob":
		return "vob"
	case ".mp3":
		return "mp3"
	case ".m4a":
		return "ipod"
	case ".wav":
		return "wav"
	case ".ogg", ".ogv", ".oga", ".opus":
		return "ogg"
	}
	return ""
}

func checkSpace(dir string, need int64) error {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return nil // unknown: let the write fail later with a clear error
	}
	free := int64(s.Bavail) * int64(s.Bsize)
	if free < need {
		return fmt.Errorf("espaço insuficiente no destino: livre %s, necessário cerca de %s", report.Bytes(free), report.Bytes(need))
	}
	return nil
}

func copyFile(ctx context.Context, from, to string, onProgress func(float64)) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	buf := make([]byte, 4<<20)
	var done int64
	for {
		if err := ctx.Err(); err != nil {
			out.Close()
			return err
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, err := out.Write(buf[:n]); err != nil {
				out.Close()
				return err
			}
			done += int64(n)
			onProgress(float64(done) / float64(max(st.Size(), 1)))
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			return rerr
		}
	}
	return out.Close()
}

func writeFile(path string, fn func(io.Writer) error) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := fn(f); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
