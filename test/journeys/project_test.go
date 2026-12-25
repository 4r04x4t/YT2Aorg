//go:build journeys && linux

package journeys

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	projectPath = "/4r04x4t/YT2Aorg/"
	// sourceCommit is the newest commit of the fake main branch, and
	// releaseTag the release that exists once github.released is set.
	sourceCommit = "0123456789abcdef0123456789abcdef01234567"
	releaseTag   = "v9.9.9"
)

// serveProject answers for this project: the installer, the newest release, its
// files and the source code.
func (g *github) serveProject(w http.ResponseWriter, r *http.Request, released bool) {
	archive := fmt.Sprintf("yt2aorg_%s_linux_%s.tar.gz", releaseTag[1:], runtime.GOARCH)
	files := "/4r04x4t/YT2Aorg/releases/download/" + releaseTag + "/"
	switch path := r.Host + r.URL.Path; {
	case path == rawHost+projectPath+"main/deploy/get.sh":
		http.ServeFile(w, r, filepath.Join(g.kit, deployDir, "get.sh"))
	case path == apiHost+"/repos"+projectPath+"releases/latest" && released:
		_, _ = fmt.Fprintf(w, `{"tag_name": %q}`, releaseTag)
	case path == codeHost+projectPath+"tar.gz/refs/heads/main",
		path == codeHost+projectPath+"tar.gz/refs/tags/"+releaseTag && released:
		_ = g.writeSource(w)
	case path == githubHost+files+"checksums.txt" && released:
		_, _ = fmt.Fprintf(w, "%s  %s\n", checksum(g.releaseArchive()), archive)
	case path == githubHost+files+archive && released:
		_, _ = w.Write(g.releaseArchive())
	default:
		http.NotFound(w, r)
	}
}

// tarball builds an archive like those of GitHub from names and contents.
type tarball struct {
	compressed *gzip.Writer
	*tar.Writer
	err error
}

func newTarball(w io.Writer) *tarball {
	compressed, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	return &tarball{compressed: compressed, Writer: tar.NewWriter(compressed), err: err}
}

func (t *tarball) add(name string, mode int64, content []byte) {
	if t.err == nil {
		t.err = t.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(content))})
	}
	if t.err == nil {
		_, t.err = t.Write(content)
	}
}

func (t *tarball) finish() error {
	for _, closer := range []io.Closer{t.Writer, t.compressed} {
		if err := closer.Close(); t.err == nil {
			t.err = err
		}
	}
	return t.err
}

// releaseArchive packs the program under test.
func (g *github) releaseArchive() []byte {
	var packed strings.Builder
	source := g.program
	if source == "" {
		source = filepath.Join(g.kit, "yt2aorg")
	}
	program, err := os.ReadFile(source) // #nosec G304 -- a file of the kit or of the journey
	t := newTarball(&packed)
	if err != nil {
		t.err = err
	}
	t.add("yt2aorg", 0o755, program)
	if err := t.finish(); err != nil {
		return nil // the checksum then fails, and the installer says so
	}
	return []byte(packed.String())
}

// writeSource writes a source tree that is built within seconds: the installer
// is the real one, and the program starts the one under test. Whether the real
// source can be built is tested where the program under test is built.
func (g *github) writeSource(w io.Writer) error {
	t := newTarball(w)
	if t.err == nil {
		// git archive names the commit like this.
		t.err = t.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header",
			PAXRecords: map[string]string{"comment": sourceCommit}})
	}
	const root = "YT2Aorg-main/"
	for _, script := range []string{"get.sh", "install.sh"} {
		content, err := os.ReadFile(filepath.Join(g.kit, deployDir, script)) // #nosec G304 -- fixed names
		if err != nil {
			t.err = err
		}
		t.add(root+"deploy/"+script, 0o755, content)
	}
	t.add(root+"go.mod", 0o644, []byte("module github.com/4r04x4t/YT2Aorg\n\ngo 1.24\n"))
	t.add(root+"internal/buildinfo/buildinfo.go", 0o644, []byte(`package buildinfo

var version, commit, date string

func String() string { return "yt2aorg " + version + " (commit " + commit + ", built " + date + ")" }
`))
	t.add(root+"cmd/yt2aorg/main.go", 0o644, fmt.Appendf(nil, `package main

import (
	"fmt"
	"os"
	"syscall"

	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println(buildinfo.String())
		return
	}
	fmt.Fprintln(os.Stderr, syscall.Exec(%q, os.Args, os.Environ()))
	os.Exit(1)
}
`, filepath.Join(g.kit, "yt2aorg")))
	return t.finish()
}
