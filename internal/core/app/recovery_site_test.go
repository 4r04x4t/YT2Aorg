package app

import (
	"crypto/md5" // #nosec G501 -- archive.org uses MD5 checksums
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// archiveSite is archive.org on the loopback interface: the item listing, the
// search and the file uploads of IA-S3.
type archiveSite struct {
	server *httptest.Server

	mu    sync.Mutex
	items map[string]*siteItem
	// puts are the accepted uploads as "<item>/<file>", oldest first.
	puts []string
	// searches counts the searches for other items.
	searches int
	// clock is the time at the site. An accepted file is listed after lag, and
	// its checksum after another sumLag.
	clock       time.Time
	lag, sumLag time.Duration
	// mediaLag is an additional lag of video and audio files.
	mediaLag time.Duration
	// down makes the item listing answer with an error.
	down bool
	// onPut, when set, may answer an upload before the site handles it.
	onPut func(w http.ResponseWriter, r *http.Request, item, name string) bool
	// afterPut, when set, runs when an upload is stored but not yet answered.
	afterPut func(item, name string)
}

type siteItem struct {
	title string
	files map[string]siteFile
}

type siteFile struct {
	body     []byte
	accepted time.Time
}

func newArchiveSite(t *testing.T) *archiveSite {
	t.Helper()
	site := &archiveSite{items: map[string]*siteItem{}, clock: recoveryStart}
	site.server = httptest.NewTLSServer(site)
	t.Cleanup(site.server.Close)
	return site
}

func (s *archiveSite) certificate() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.server.Certificate().Raw})
}

func (s *archiveSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPut:
		s.put(w, r)
	case strings.HasPrefix(r.URL.Path, "/metadata/"):
		s.list(w, strings.TrimPrefix(r.URL.Path, "/metadata/"))
	case r.URL.Path == "/advancedsearch.php":
		s.configure(func(s *archiveSite) { s.searches++ })
		_, _ = io.WriteString(w, `{"response":{"numFound":0,"start":0,"docs":[]}}`)
	case r.URL.Query().Has("check_auth"):
		_, _ = io.WriteString(w, `{"authorized":true}`)
	default:
		http.Error(w, "unexpected request", http.StatusBadRequest)
	}
}

func (s *archiveSite) put(w http.ResponseWriter, r *http.Request) {
	id, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	s.mu.Lock()
	onPut, afterPut := s.onPut, s.afterPut
	s.mu.Unlock()
	if onPut != nil && onPut(w, r, id, name) {
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil || r.Header.Get("Content-MD5") != md5Hex(body) {
		http.Error(w, "incomplete or damaged body", http.StatusBadRequest)
		return
	}
	if !s.store(id, name, r.Header, body) {
		http.Error(w, "no such item", http.StatusNotFound)
		return
	}
	if afterPut != nil {
		afterPut(id, name)
	}
}

func (s *archiveSite) store(id, name string, header http.Header, body []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.items[id]
	if item == nil {
		if header.Get("X-Amz-Auto-Make-Bucket") != "1" {
			return false
		}
		item = &siteItem{title: header.Get("X-Archive-Meta-Title"), files: map[string]siteFile{}}
		s.items[id] = item
	}
	item.files[name] = siteFile{body: body, accepted: s.clock}
	s.puts = append(s.puts, id+"/"+name)
	return true
}

// list answers like the Metadata API of an item with uploaded files: the
// archive adds records, a thumbnail and derived files of its own.
func (s *archiveSite) list(w http.ResponseWriter, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	item := s.items[id]
	var files []map[string]string
	if item != nil {
		for _, name := range slices.Sorted(maps.Keys(item.files)) {
			files = append(files, s.entry(name, item.files[name])...)
		}
	}
	if len(files) == 0 {
		_, _ = io.WriteString(w, "{}")
		return
	}
	files = append(files,
		map[string]string{"name": "__ia_thumb.jpg", "source": "original", "format": "Item Tile", "size": "9", "md5": md5Hex([]byte("tile"))},
		map[string]string{"name": id + "_archive.torrent", "source": "metadata", "format": "Archive BitTorrent", "size": "9"},
		map[string]string{"name": id + "_files.xml", "source": "original", "format": "Metadata", "md5": md5Hex([]byte("files"))},
		map[string]string{"name": id + "_meta.sqlite", "source": "original", "format": "Metadata", "size": "9"},
		map[string]string{"name": id + "_meta.xml", "source": "original", "format": "Metadata", "size": "9", "md5": md5Hex([]byte("meta"))},
	)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"metadata": map[string]string{"identifier": id, "title": item.title}, "files": files,
	})
}

func (s *archiveSite) entry(name string, file siteFile) []map[string]string {
	age := s.clock.Sub(file.accepted)
	if domain.IsMediaFile(name) {
		age -= s.mediaLag
	}
	if age < s.lag || age < 0 {
		return nil
	}
	entry := map[string]string{"name": name, "source": "original", "format": "Unknown", "size": fmt.Sprint(len(file.body))}
	if age >= s.lag+s.sumLag {
		entry["md5"] = md5Hex(file.body)
	}
	if !domain.IsMediaFile(name) {
		return []map[string]string{entry}
	}
	derived := strings.TrimSuffix(name, path.Ext(name)) + ".ia.mp4"
	return []map[string]string{entry, {"name": derived, "source": "derivative", "format": "h.264 IA", "original": name, "size": "9"}}
}

// add puts a file of somebody else into the item of the recovery tests and creates
// the item if needed.
func (s *archiveSite) add(name, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items[recoveryItem] == nil {
		s.items[recoveryItem] = &siteItem{title: "somebody else's", files: map[string]siteFile{}}
	}
	s.items[recoveryItem].files[name] = siteFile{body: []byte(body)}
}

func (s *archiveSite) remove(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items[recoveryItem].files, name)
}

func (s *archiveSite) setClock(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clock = now
}

// configure changes the site.
func (s *archiveSite) configure(change func(*archiveSite)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s)
}

// files returns the content of that item by file name.
func (s *archiveSite) files() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	if item := s.items[recoveryItem]; item != nil {
		for name, file := range item.files {
			out[name] = string(file.body)
		}
	}
	return out
}

func (s *archiveSite) identifiers() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.items))
}

func (s *archiveSite) uploads() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.puts)
}

func md5Hex(body []byte) string {
	sum := md5.Sum(body) // #nosec G401 -- checksum, not security
	return hex.EncodeToString(sum[:])
}
