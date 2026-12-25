//go:build journeys && linux

package journeys

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os/exec"
	"path"
	"strings"
	"sync"
)

// github offers the releases that `yt2aorg setup` installs. The programs are
// small scripts that start the ones of this machine. It also has the installer,
// the source and, once released is set, a release of YT2Aorg.
type github struct {
	kit string
	// program is what a release holds, "" for the one under test.
	program string

	mu       sync.Mutex
	released bool
	log      []string
}

func (g *github) requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.log...)
}

func (g *github) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := path.Base(r.URL.Path)
	g.mu.Lock()
	g.log = append(g.log, r.URL.Path)
	released := g.released
	g.mu.Unlock()
	if strings.Contains(r.URL.Path, projectPath) {
		g.serveProject(w, r, released)
		return
	}
	asset, wantsSum := strings.CutSuffix(name, ".sha256sum")
	switch {
	case strings.HasPrefix(r.URL.Path, "/yt-dlp/yt-dlp/releases/latest/download/"):
		if name != "SHA2-256SUMS" {
			_, _ = w.Write(launcher("yt-dlp"))
			return
		}
		for _, asset := range []string{"yt-dlp", "yt-dlp_linux", "yt-dlp_linux_aarch64", "yt-dlp_musllinux", "yt-dlp_musllinux_aarch64"} {
			_, _ = fmt.Fprintf(w, "%s  %s\n", checksum(launcher("yt-dlp")), asset)
		}
	case strings.HasPrefix(r.URL.Path, "/denoland/deno/releases/latest/download/"):
		if wantsSum {
			_, _ = fmt.Fprintf(w, "%s  %s\n", checksum(denoZip()), asset) // #nosec G705 -- plain text for one program
			return
		}
		_, _ = w.Write(denoZip())
	default:
		http.NotFound(w, r)
	}
}

// launcher is a script that runs the program of this machine, or for Deno,
// which the journeys do not need, one that only knows its version.
func launcher(tool string) []byte {
	if real, err := exec.LookPath(tool); err == nil {
		return []byte("#!/bin/sh\nexec '" + real + "' \"$@\"\n")
	}
	return []byte("#!/bin/sh\necho 'deno 2.0.0 (journeys)'\n")
}

func denoZip() []byte {
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	file, err := archive.Create("deno")
	if err == nil {
		_, _ = file.Write(launcher("deno"))
	}
	_ = archive.Close()
	return buffer.Bytes()
}

func checksum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
