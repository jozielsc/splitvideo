package ffbin

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExtractEmbedded(t *testing.T) {
	if testing.Short() {
		t.Skip("extração completa (~10 s) pulada em -short")
	}
	m, err := EmbeddedManifest()
	if err != nil {
		t.Skip("build sem ffmpeg embutido (rode make ffmpeg)")
	}
	dir := filepath.Join(t.TempDir(), "ff")
	start := time.Now()
	if err := ensureExtracted(m, dir); err != nil {
		t.Fatal(err)
	}
	t.Logf("extração + verificação SHA-256: %v", time.Since(start))
	if !extractedOK(m, dir) {
		t.Fatal("extração não reconhecida como válida")
	}
	// Second call is a no-op.
	start = time.Now()
	if err := ensureExtracted(m, dir); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("segunda chamada lenta: %v", d)
	}
	// A truncated binary is detected and re-extracted.
	if err := os.Truncate(filepath.Join(dir, "ffprobe"), 10); err != nil {
		t.Fatal(err)
	}
	if extractedOK(m, dir) {
		t.Fatal("binário truncado não detectado")
	}
	if err := ensureExtracted(m, dir); err != nil {
		t.Fatal(err)
	}
	if !extractedOK(m, dir) {
		t.Fatal("re-extração falhou")
	}
}
