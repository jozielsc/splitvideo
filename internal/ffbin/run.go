package ffbin

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// tailBuffer keeps the last max bytes written to it (for error messages).
type tailBuffer struct {
	buf bytes.Buffer
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf.Write(p)
	if over := t.buf.Len() - t.max; over > 0 {
		t.buf.Next(over)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return strings.TrimSpace(t.buf.String()) }

// Command builds an exec.Cmd that is terminated gracefully (SIGTERM, then
// SIGKILL after a grace period) when ctx is cancelled.
func Command(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// Output runs a command and returns its stdout. On failure the error carries
// the tail of stderr.
func Output(ctx context.Context, bin string, args ...string) ([]byte, error) {
	cmd := Command(ctx, bin, args...)
	stderr := &tailBuffer{max: 8 << 10}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, wrapErr(ctx, bin, err, stderr.String())
	}
	return out, nil
}

// Stream runs a command and hands its stdout to consume while it runs.
func Stream(ctx context.Context, bin string, args []string, consume func(io.Reader) error) error {
	cmd := Command(ctx, bin, args...)
	stderr := &tailBuffer{max: 8 << 10}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	cerr := consume(stdout)
	if cerr != nil {
		_ = cmd.Process.Kill()
		_, _ = io.Copy(io.Discard, stdout)
	}
	werr := cmd.Wait()
	if cerr != nil {
		return cerr
	}
	if werr != nil {
		return wrapErr(ctx, bin, werr, stderr.String())
	}
	return nil
}

// RunFFmpeg runs ffmpeg with "-progress pipe:1" appended and reports the
// fraction done (0..1) computed from out_time against duration seconds.
func RunFFmpeg(ctx context.Context, t Tools, args []string, duration float64, onProgress func(float64)) error {
	full := append([]string{"-hide_banner", "-nostdin", "-v", "error", "-nostats", "-progress", "pipe:1"}, args...)
	return Stream(ctx, t.FFmpeg, full, func(r io.Reader) error {
		ParseProgress(r, duration, onProgress)
		return nil
	})
}

// ParseProgress reads ffmpeg "-progress" key=value output and calls
// onProgress with the completed fraction.
func ParseProgress(r io.Reader, duration float64, onProgress func(float64)) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok || onProgress == nil {
			continue
		}
		switch k {
		case "out_time_us", "out_time_ms": // both are microseconds
			us, err := strconv.ParseInt(v, 10, 64)
			if err != nil || duration <= 0 || us < 0 {
				continue
			}
			f := float64(us) / 1e6 / duration
			if f > 1 {
				f = 1
			}
			onProgress(f)
		case "progress":
			if v == "end" {
				onProgress(1)
			}
		}
	}
}

func wrapErr(ctx context.Context, bin string, err error, stderr string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	name := bin
	if i := strings.LastIndexByte(bin, '/'); i >= 0 {
		name = bin[i+1:]
	}
	if stderr == "" {
		return fmt.Errorf("%s falhou: %w", name, err)
	}
	return fmt.Errorf("%s falhou: %w\n%s", name, err, stderr)
}
