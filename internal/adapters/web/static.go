package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
)

const (
	indexFile = "index.html"
	// assetCache is for files whose names contain a hash of their content.
	assetCache = "public, max-age=31536000, immutable"
)

// assets is the built page, held in memory.
type assets struct {
	files map[string]asset
	// build names this version of the page.
	build string
}

type asset struct {
	body, gzipped []byte
	contentType   string
	etag          string
}

func loadAssets(files fs.FS) (*assets, error) {
	loaded := &assets{files: make(map[string]asset)}
	err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		loaded.files[name], err = newAsset(name, body)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("load the web page: %w", err)
	}
	index, ok := loaded.files[indexFile]
	if !ok {
		return nil, errors.New("load the web page: " + indexFile + " is missing")
	}
	sum := sha256.Sum256(index.body)
	loaded.build = hex.EncodeToString(sum[:8])
	return loaded, nil
}

func newAsset(name string, body []byte) (asset, error) {
	kind, compress := contentType(name)
	sum := sha256.Sum256(body)
	file := asset{body: body, contentType: kind, etag: hex.EncodeToString(sum[:16])}
	if !compress {
		return file, nil
	}
	var buffer bytes.Buffer
	writer, err := gzip.NewWriterLevel(&buffer, gzip.BestCompression)
	if err == nil {
		_, err = writer.Write(body)
	}
	if err == nil {
		err = writer.Close()
	}
	if err != nil {
		return asset{}, fmt.Errorf("compress %s: %w", name, err)
	}
	if buffer.Len() < len(body) {
		file.gzipped = buffer.Bytes()
	}
	return file, nil
}

// contentType does not ask the operating system, whose answer may differ. An
// unknown file is only offered as a download.
func contentType(name string) (kind string, compress bool) {
	switch path.Ext(name) {
	case ".html":
		return "text/html; charset=utf-8", true
	case ".js":
		return "text/javascript; charset=utf-8", true
	case ".css":
		return "text/css; charset=utf-8", true
	case ".json":
		return "application/json", true
	case ".webmanifest":
		return "application/manifest+json", true
	case ".svg":
		return "image/svg+xml", true
	case ".txt":
		return "text/plain; charset=utf-8", true
	case ".png":
		return "image/png", false
	default:
		return "application/octet-stream", false
	}
}

// servePage answers every address outside the API: a file of the page when
// there is one, otherwise the page itself, which knows its own addresses.
func (s *Server) servePage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	file, ok := s.assets.files[name]
	switch {
	case ok && strings.HasPrefix(name, "assets/"):
		w.Header().Set("Cache-Control", assetCache)
	case ok:
	case strings.Contains(path.Base("/"+name), "."):
		http.Error(w, "not found", http.StatusNotFound)
		return
	default:
		file = s.assets.files[indexFile]
	}
	header := w.Header()
	header.Set("Content-Type", file.contentType)
	// Weak, because the compressed form has the same one.
	header.Set("ETag", `W/"`+file.etag+`"`)
	body := file.body
	if file.gzipped != nil {
		header.Add("Vary", "Accept-Encoding")
		if acceptsGzip(r) {
			header.Set("Content-Encoding", "gzip")
			body = file.gzipped
		}
	}
	if strings.Contains(r.Header.Get("If-None-Match"), file.etag) {
		header.Del("Content-Encoding")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	header.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

func acceptsGzip(r *http.Request) bool {
	for _, offer := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		coding, weight, _ := strings.Cut(strings.ReplaceAll(offer, " ", ""), ";")
		if strings.EqualFold(coding, "gzip") {
			value, err := strconv.ParseFloat(strings.TrimPrefix(weight, "q="), 64)
			return err != nil || value > 0
		}
	}
	return false
}
