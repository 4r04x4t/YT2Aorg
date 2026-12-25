//go:build journeys && linux

package journeys

import (
	"bytes"
	"crypto/md5" // #nosec G501 -- IA-S3 uses MD5 checksums
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// archive behaves like archive.org as far as docs/research, ADR-0004 and the
// tests of internal/adapters/iarchive describe it:
//
//   - A PUT needs a Content-Length and may carry a Content-MD5, which counts.
//   - The first PUT creates the item before its file has arrived. An upload
//     that breaks off leaves the item behind, without that file.
//   - Tasks run later: the item, its files and their sizes are listed after
//     listDelay, their checksums after sumDelay and the search after
//     searchDelay. Until then the Metadata API answers {}.
//   - Items list files that nobody uploaded.
//   - A busy server refuses with 503 SlowDown, and so does the spam check, which
//     says so in the resource.
type archive struct {
	mu sync.Mutex

	listDelay, sumDelay, searchDelay time.Duration
	// busy is how many PUTs are still refused with 503 SlowDown.
	busy int
	// spam holds the items that the spam check refuses.
	spam map[string]bool
	// authAnswer replaces the answer to the check of the access keys.
	authAnswer string
	// hold, when set, is asked for every PUT; see holdUpload.
	hold func(item, name string) *heldUpload

	items map[string]*item
	log   []string
}

type item struct {
	created  time.Time
	metadata map[string][]string
	files    []*storedFile
	// listed are the uploaded files that the last listing told about.
	listed []string
}

type storedFile struct {
	name   string
	body   []byte
	sum    string
	stored time.Time
}

// heldUpload is an upload that archive.org has received only in part.
type heldUpload struct {
	arrived chan struct{}
	release chan struct{}
	once    sync.Once
	// whole means that the file has arrived and only its answer is held.
	whole bool
}

func newArchive() *archive { return &archive{items: map[string]*item{}, spam: map[string]bool{}} }

// holdUpload stops the next upload of a media file on its way. Receive from
// arrived to wait for it and close release to let it continue.
func (a *archive) holdUpload() *heldUpload { return a.holdUploadOf("") }

// holdUploadOf is holdUpload for the media file with this name.
func (a *archive) holdUploadOf(file string) *heldUpload {
	held := &heldUpload{arrived: make(chan struct{}), release: make(chan struct{})}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hold = func(_, name string) *heldUpload {
		if !isMedia(name) || file != "" && name != file {
			return nil
		}
		a.hold = nil
		return held
	}
	return held
}

// holdAnswer takes the next media file whole and does not answer.
func (a *archive) holdAnswer() *heldUpload {
	held := a.holdUpload()
	held.whole = true
	return held
}

func (h *heldUpload) wait(r *http.Request) {
	h.once.Do(func() { close(h.arrived) })
	select {
	case <-h.release:
	case <-r.Context().Done():
	case <-time.After(commandLimit):
	}
}

// setSpam lets the spam check refuse an item, or allow it again.
func (a *archive) setSpam(id string, refused bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.spam[id] = refused
}

func (a *archive) note(format string, args ...any) {
	a.log = append(a.log, time.Now().Format("15:04:05.000 ")+fmt.Sprintf(format, args...))
}

func (a *archive) history() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.log)
}

// count returns how many lines of the history contain text.
func (a *archive) count(text string) int {
	n := 0
	for _, line := range a.history() {
		if strings.Contains(line, text) {
			n++
		}
	}
	return n
}

// stored returns the names of an item's uploaded files, or nil when there is
// no such item.
func (a *archive) stored(id string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	found := a.items[id]
	if found == nil {
		return nil
	}
	return found.names()
}

func (a *archive) identifiers() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Sorted(maps.Keys(a.items))
}

func (a *archive) serveS3(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Query().Has("check_auth") {
		a.checkAuth(w, r)
		return
	}
	id, name, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if r.Method != http.MethodPut || !ok || name == "" {
		s3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "The specified method is not allowed.", "")
		return
	}
	a.put(w, r, id, name)
}

// checkAuth answers like the endpoint that the internetarchive library uses
// for `ia configure --whoami`: always 200, with an error text for bad keys.
func (a *archive) checkAuth(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	answer := `{"authorized":true,"username":"` + userName + `@example.org"}`
	if keyError(r) != "" {
		answer = `{"error":"The AWS Access Key Id you provided does not exist in our records."}`
	}
	if a.authAnswer != "" {
		answer = a.authAnswer
	}
	a.note("GET check_auth -> %s", answer)
	_, _ = io.WriteString(w, answer)
}

// keyError returns the S3 error code for the keys of r, or "".
func keyError(r *http.Request) string {
	access, secret, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Authorization"), "LOW "), ":")
	switch {
	case access != accessKey:
		return "InvalidAccessKeyId"
	case secret != secretKey:
		return "SignatureDoesNotMatch"
	}
	return ""
}

func (a *archive) put(w http.ResponseWriter, r *http.Request, id, name string) {
	held, problem := a.accept(r, id, name)
	if problem != nil {
		s3Error(w, problem.status, problem.code, problem.message, problem.resource)
		return
	}
	body, err := readHeld(r, held)
	if err != nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.note("PUT %s/%s broke off after %d of %d bytes", id, name, len(body), r.ContentLength)
		return
	}
	digest := md5.Sum(body) // #nosec G401 -- IA-S3 uses MD5 checksums
	sum := hex.EncodeToString(digest[:])
	if want := r.Header.Get("Content-MD5"); want != "" && !strings.EqualFold(want, sum) {
		s3Error(w, http.StatusBadRequest, "BadDigest", "The Content-MD5 you specified did not match what we received.", "")
		return
	}
	a.mu.Lock()
	a.items[id].store(&storedFile{name: name, body: body, sum: sum, stored: time.Now()})
	a.note("PUT %s/%s -> 200 (%d bytes)", id, name, len(body))
	a.mu.Unlock()
	if held != nil && held.whole {
		held.wait(r)
	}
	w.WriteHeader(http.StatusOK)
}

type s3Problem struct {
	status                  int
	code, message, resource string
}

// accept checks the headers of a PUT and creates the item. As on archive.org
// that happens before the file is there.
func (a *archive) accept(r *http.Request, id, name string) (*heldUpload, *s3Problem) {
	a.mu.Lock()
	defer a.mu.Unlock()
	problem := a.refusal(r, id)
	if problem != nil {
		a.note("PUT %s/%s -> %d %s", id, name, problem.status, problem.code)
		return nil, problem
	}
	if a.items[id] == nil {
		a.items[id] = &item{created: time.Now(), metadata: metadataOf(r.Header)}
	}
	if a.hold == nil {
		return nil, nil
	}
	return a.hold(id, name), nil
}

func (a *archive) refusal(r *http.Request, id string) *s3Problem {
	switch code := keyError(r); {
	case a.busy > 0:
		a.busy--
		return &s3Problem{http.StatusServiceUnavailable, "SlowDown", "Please reduce your request rate.", ""}
	case r.ContentLength < 0:
		return &s3Problem{http.StatusLengthRequired, "MissingContentLength", "You must provide the Content-Length HTTP header.", ""}
	case code != "":
		return &s3Problem{http.StatusForbidden, code, "The keys you provided are not valid.", ""}
	case a.spam[id]:
		return &s3Problem{http.StatusServiceUnavailable, "SlowDown", "Please reduce your request rate.",
			"Your upload of " + id + " from username " + userName + "@example.org appears to be spam. " +
				"If you believe this is a mistake, contact info@archive.org and include this entire message in your email."}
	case a.items[id] != nil:
		return nil
	case r.Header.Get("x-amz-auto-make-bucket") != "1":
		return &s3Problem{http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist.", ""}
	}
	switch target := r.Header.Get("x-archive-meta-collection"); target {
	case "opensource_movies", "opensource_audio", "test_collection", collection:
		return nil
	default:
		return &s3Problem{http.StatusForbidden, "AccessDenied", "Access Denied - You lack sufficient privileges to write to the collection " + target, ""}
	}
}

// swallowed is more than the buffers of a connection take. The program has handed over the
// whole of a smaller file while archive.org has read half of it, and the rest arrives
// even when the program is killed. That is holdAnswer, not an upload that broke off.
const swallowed = 4 << 20

// readHeld reads the body. It pauses after the first megabyte when the upload is held, and before the
// beginning of a small file: the program waits for the answer to its headers.
func readHeld(r *http.Request, held *heldUpload) ([]byte, error) {
	if held == nil || held.whole {
		return readAll(r.Body, nil)
	}
	before := int64(1 << 20)
	if r.ContentLength < swallowed {
		before = 0
	}
	first, err := readAll(io.LimitReader(r.Body, before), nil)
	if err != nil {
		return first, err
	}
	held.wait(r)
	return readAll(r.Body, first)
}

func readAll(source io.Reader, start []byte) ([]byte, error) {
	buffer := bytes.NewBuffer(start)
	_, err := buffer.ReadFrom(source)
	return buffer.Bytes(), err
}

func (i *item) store(file *storedFile) {
	i.files = slices.DeleteFunc(i.files, func(old *storedFile) bool { return old.name == file.name })
	i.files = append(i.files, file)
}

// numberedField matches x-archive-meta01-subject and the like.
var numberedField = regexp.MustCompile(`^x-archive-meta(\d*)-(.+)$`)

// metadataOf decodes the item's fields from the headers of the first PUT.
func metadataOf(header http.Header) map[string][]string {
	fields := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(header)) {
		match := numberedField.FindStringSubmatch(strings.ToLower(name))
		if match == nil {
			continue
		}
		value := header.Get(name)
		if quoted, ok := strings.CutPrefix(value, "uri("); ok {
			if plain, err := url.PathUnescape(strings.TrimSuffix(quoted, ")")); err == nil {
				value = plain
			}
		}
		key := strings.ReplaceAll(match[2], "--", "_")
		fields[key] = append(fields[key], value)
	}
	return fields
}

func s3Error(w http.ResponseWriter, status int, code, message, resource string) {
	w.Header().Set("Content-Type", "application/xml")
	if status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "1")
	}
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<?xml version='1.0' encoding='UTF-8'?>\n<Error><Code>%s</Code><Message>%s</Message>"+
		"<Resource>%s</Resource><RequestId>journey</RequestId></Error>", code, message, resource)
}

func (a *archive) serveAPI(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if id, ok := strings.CutPrefix(r.URL.Path, "/metadata/"); ok {
		document := a.document(id)
		a.note("GET metadata %s -> %d files", id, strings.Count(document, `"name"`))
		_, _ = io.WriteString(w, document)
		return
	}
	if r.URL.Path == "/advancedsearch.php" {
		a.search(w, r.URL.Query())
		return
	}
	a.note("%s %s -> 404", r.Method, r.URL.Path)
	http.NotFound(w, r)
}

// document is the answer of the Metadata API.
func (a *archive) document(id string) string {
	found := a.items[id]
	if found == nil || time.Since(found.created) < a.listDelay {
		return "{}"
	}
	type entry struct {
		Name   string `json:"name"`
		Source string `json:"source"`
		Format string `json:"format"`
		Size   string `json:"size,omitempty"`
		MD5    string `json:"md5,omitempty"`
	}
	// The archive's own files. It lists itself without a size.
	entries := []entry{
		{Name: id + "_files.xml", Source: "original", Format: "Metadata"},
		{Name: id + "_meta.sqlite", Source: "original", Format: "Metadata", Size: "11264", MD5: strings.Repeat("a", 32)},
		{Name: id + "_meta.xml", Source: "original", Format: "Metadata", Size: "1210", MD5: strings.Repeat("b", 32)},
	}
	found.listed = nil
	for _, file := range found.files {
		age := time.Since(file.stored)
		if age < a.listDelay {
			continue
		}
		listed := entry{Name: file.name, Source: "original", Format: formatOf(file.name), Size: strconv.Itoa(len(file.body))}
		if age >= a.sumDelay {
			listed.MD5 = file.sum
		}
		entries = append(entries, listed)
		found.listed = append(found.listed, file.name)
		if isMedia(file.name) {
			entries = append(entries, entry{Name: "__ia_thumb.jpg", Source: "original", Format: "Item Tile", Size: "5012", MD5: strings.Repeat("c", 32)})
		}
	}
	fields := map[string]any{"identifier": id}
	for key, values := range found.metadata {
		fields[key] = values
		if len(values) == 1 {
			fields[key] = values[0]
		}
	}
	body, err := json.Marshal(map[string]any{
		"created": found.created.Unix(), "files": entries, "files_count": len(entries), "metadata": fields,
	})
	if err != nil {
		return `{"error":"` + err.Error() + `"}`
	}
	return string(body)
}

func formatOf(name string) string {
	switch filepath.Ext(name) {
	case ".mp4":
		return "h.264"
	case ".webm":
		return "WebM"
	case ".mkv":
		return "Matroska"
	case ".m4a":
		return "Apple Lossless Audio"
	case ".json":
		return "JSON"
	case ".jpg":
		return "JPEG"
	case ".vtt":
		return "Web Video Text Tracks"
	}
	return "Unknown"
}

// queryField finds the fields of a query such as identifier:("a" OR "b") OR
// originalurl:("c"), and quoted the phrases of one field.
var (
	queryField = regexp.MustCompile(`(identifier|originalurl):\(((?:"(?:[^"\\]|\\.)*"(?: OR )?)+)\)`)
	quoted     = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)
)

// search supports the only queries that yt2aorg sends.
func (a *archive) search(w http.ResponseWriter, query url.Values) {
	docs := []map[string]any{}
	for _, id := range slices.Sorted(maps.Keys(a.items)) {
		found := a.items[id]
		if time.Since(found.created) < a.searchDelay || !found.matches(id, query.Get("q")) {
			continue
		}
		doc := map[string]any{"identifier": id, "originalurl": strings.Join(found.metadata["originalurl"], " ")}
		if slices.Contains(query["fl[]"], "format") {
			formats := []string{"Metadata"}
			for _, file := range found.files {
				formats = append(formats, formatOf(file.name))
			}
			doc["format"] = formats
		}
		docs = append(docs, doc)
	}
	a.note("GET search %s -> %d items", query.Get("q"), len(docs))
	_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"numFound": len(docs), "start": 0, "docs": docs}})
}

// matches reports whether one of the phrases of query is in its field.
func (i *item) matches(id, query string) bool {
	values := map[string]string{"identifier": id, "originalurl": strings.Join(i.metadata["originalurl"], " ")}
	for _, field := range queryField.FindAllStringSubmatch(query, -1) {
		for _, phrase := range quoted.FindAllStringSubmatch(field[2], -1) {
			if strings.Contains(values[field[1]], strings.ReplaceAll(phrase[1], `\`, "")) {
				return true
			}
		}
	}
	return false
}
