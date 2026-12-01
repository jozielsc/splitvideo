// Command packffmpeg packs ffmpeg and ffprobe into internal/ffbin/assets as an
// xz-compressed tar plus a manifest with their SHA-256. Used by
// scripts/fetch-ffmpeg.sh; not part of the app. Requires the "xz" command.
//
// One xz stream with a dictionary larger than ffmpeg itself lets the encoder
// reuse the code ffmpeg and ffprobe share (≈52 MB instead of ≈120 MB).
package main

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"

	"splitvideo/internal/ffbin"
)

func main() {
	out := flag.String("out", "internal/ffbin/assets", "output directory")
	version := flag.String("version", "", "ffmpeg build identifier")
	source := flag.String("source", "", "download URL of the build")
	license := flag.String("license", "", "ffmpeg LICENSE file to embed (optional)")
	flag.Parse()
	if flag.NArg() != 2 || *version == "" {
		log.Fatal("uso: packffmpeg -version V [-source URL] [-license FILE] <ffmpeg> <ffprobe>")
	}
	bins := map[string]string{"ffmpeg": flag.Arg(0), "ffprobe": flag.Arg(1)}

	m := ffbin.Manifest{Version: *version, Source: *source, Archive: "ffmpeg.tar.xz",
		SHA256: map[string]string{}, Sizes: map[string]int64{}}
	archive := filepath.Join(*out, m.Archive)
	tarPath := archive + ".tar.tmp"
	f, err := os.Create(tarPath)
	check(err)
	defer os.Remove(tarPath)
	tw := tar.NewWriter(f)
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		path := bins[name]
		st, err := os.Stat(path)
		check(err)
		check(tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: st.Size(), Typeflag: tar.TypeReg}))
		in, err := os.Open(path)
		check(err)
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(tw, h), in)
		check(err)
		in.Close()
		m.SHA256[name] = hex.EncodeToString(h.Sum(nil))
		m.Sizes[name] = st.Size()
	}
	check(tw.Close())
	check(f.Close())

	// Dictionary must stay ≤ ffbin.XZDictCap (decoder memory limit).
	out2, err := os.Create(archive + ".tmp")
	check(err)
	cmd := exec.Command("xz", "-c", "-T1", fmt.Sprintf("--lzma2=preset=6,dict=%dMiB", ffbin.XZDictCap>>20), tarPath)
	cmd.Stdout, cmd.Stderr = out2, os.Stderr
	check(cmd.Run())
	check(out2.Close())
	check(os.Rename(archive+".tmp", archive))

	if *license != "" {
		data, err := os.ReadFile(*license)
		check(err)
		check(os.WriteFile(filepath.Join(*out, "FFMPEG_LICENSE.txt"), data, 0o644))
	}
	j, err := json.MarshalIndent(m, "", "  ")
	check(err)
	check(os.WriteFile(filepath.Join(*out, "manifest.json"), append(j, '\n'), 0o644))
	st, _ := os.Stat(archive)
	fmt.Printf("ffmpeg embutido: %s (%.1f MB)\n", archive, float64(st.Size())/1e6)
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
