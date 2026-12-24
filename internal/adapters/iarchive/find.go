package iarchive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ErrNoIdentifier reports a Client built without WithIdentifier.
var ErrNoIdentifier = errors.New("iarchive: no identifier function configured")

// ErrSearch reports that archive.org's advanced search answered with an
// error document or an unexpected body, so absence cannot be confirmed.
var ErrSearch = errors.New("internet archive search failed")

// errAnswerTooLarge reports an API answer over the size limit.
var errAnswerTooLarge = errors.New("answer too large")

const (
	searchRows     = 50
	searchMaxPages = 20
)

// itemMetadata is the part of a Metadata API document the client uses.
type itemMetadata struct {
	Files    []iaFile `json:"files"`
	Metadata struct {
		OriginalURL json.RawMessage `json:"originalurl"`
	} `json:"metadata"`
}

// iaFile is one entry of an item's file list.
type iaFile struct {
	Name   string    `json:"name"`
	Size   flexInt64 `json:"size"`
	MD5    string    `json:"md5"`
	Format string    `json:"format"`
}

// flexInt64 tracks whether archive.org supplied a number or a string size.
type flexInt64 struct {
	value int64
	known bool
}

// UnmarshalJSON accepts 12, "12", "" and null.
func (n *flexInt64) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*n = flexInt64{}
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("size %s: %w", b, err)
	}
	*n = flexInt64{value: v, known: true}
	return nil
}

// isMediaExt reports whether ext (lower case, with dot) is a video or audio
// container.
func isMediaExt(ext string) bool {
	switch ext {
	case ".mp4", ".m4v", ".webm", ".mkv", ".mov", ".avi", ".flv", ".3gp", ".ts", ".mpg",
		".mpeg", ".ogv", ".wmv", ".m4a", ".mp3", ".ogg", ".oga", ".opus", ".flac", ".wav",
		".aac", ".weba", ".wma":
		return true
	}
	return false
}

// isMediaFormat reports whether an archive.org format name is video or audio.
func isMediaFormat(format string) bool {
	format = strings.ToLower(format)
	for _, mf := range []string{
		"mpeg", "h.264", "h.265", "webm", "matroska", "quicktime", "mp3", "ogg", "flac",
		"opus", "aac", "wave", "avi", "flash video", "windows media", "mp4",
	} {
		if strings.Contains(format, mf) {
			return true
		}
	}
	return false
}

// hasMedia reports whether any file is a video or audio file, by extension
// or by archive.org's format name.
func (m itemMetadata) hasMedia() bool {
	for _, f := range m.Files {
		if isMediaExt(strings.ToLower(path.Ext(f.Name))) || isMediaFormat(f.Format) {
			return true
		}
	}
	return false
}

// Find reports whether info is already archived: first under its tubeup
// identifier through the Metadata API, then by searching originalurl for the
// page URL or the video ID under any identifier.
//
// An item under the identifier whose originalurl proves that it holds a
// different video does not count. When the search finds nothing either, the
// error is domain.ErrIdentifierTaken: the video is not archived, and
// uploading it would write into that other item.
func (c *Client) Find(ctx context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	if c.identifier == nil {
		return domain.ExistingItem{}, false, ErrNoIdentifier
	}
	var taken error
	if id := c.identifier(info); id != "" {
		md, found, err := c.metadata(ctx, id)
		if err != nil {
			return domain.ExistingItem{}, false, err
		}
		if found {
			source := md.takenByOther(id, info)
			if source == "" {
				return c.existing(id, md), true, nil
			}
			taken = identifierTaken(id, source, info)
		}
	}
	id, err := c.search(ctx, info)
	if err != nil {
		return domain.ExistingItem{}, false, err
	}
	if id == "" {
		return domain.ExistingItem{}, false, taken
	}
	md, found, err := c.metadata(ctx, id)
	if err != nil {
		return domain.ExistingItem{}, false, err
	}
	if !found {
		return domain.ExistingItem{}, false, fmt.Errorf("%w: search hit has no item metadata", ErrSearch)
	}
	return c.existing(id, md), true, nil
}

func (c *Client) existing(id string, md itemMetadata) domain.ExistingItem {
	files := make([]string, 0, len(md.Files))
	for _, file := range md.Files {
		files = append(files, file.Name)
	}
	return domain.ExistingItem{
		Identifier: id,
		URL:        c.archiveURL + "/details/" + id,
		HasMedia:   md.hasMedia(),
		Files:      files,
	}
}

// metadata fetches an item's Metadata API document. found is false when the
// API answers {} (no such item).
func (c *Client) metadata(ctx context.Context, id string) (itemMetadata, bool, error) {
	u := c.archiveURL + "/metadata/" + url.PathEscape(id)
	body, err := c.getJSON(ctx, u)
	if err != nil {
		return itemMetadata{}, false, err
	}
	var md itemMetadata
	var object map[string]json.RawMessage
	if err := json.Unmarshal(body, &object); err != nil {
		return md, false, fmt.Errorf("metadata of %s: %w", id, err)
	}
	if object == nil {
		return md, false, fmt.Errorf("metadata of %s: expected an object", id)
	}
	if len(object) == 0 {
		return md, false, nil
	}
	if _, ok := object["error"]; ok {
		return md, false, fmt.Errorf("metadata of %s: server returned an error", id)
	}
	rawMetadata, hasMetadata := object["metadata"]
	if hasMetadata {
		var metadata map[string]json.RawMessage
		if err := json.Unmarshal(rawMetadata, &metadata); err != nil || metadata == nil {
			return md, false, fmt.Errorf("metadata of %s: invalid metadata object", id)
		}
	}
	rawFiles, hasFiles := object["files"]
	if !hasMetadata && (!hasFiles || bytes.Equal(bytes.TrimSpace(rawFiles), []byte("null"))) {
		return md, false, fmt.Errorf("metadata of %s: no item metadata or file list", id)
	}
	if err := json.Unmarshal(body, &md); err != nil {
		return itemMetadata{}, false, fmt.Errorf("metadata of %s: %w", id, err)
	}
	return md, true, nil
}

// search returns the identifier of the first item whose originalurl matches
// the video (see matchesVideo), or "" when there is none.
func (c *Client) search(ctx context.Context, info domain.Info) (string, error) {
	id := info.ID
	if info.WebpageURL != "" && namesFiles(info.Extractor) {
		// A file name such as "video" matches thousands of unrelated items.
		id = ""
	}
	var terms []string
	for _, v := range []string{info.WebpageURL, id} {
		if v != "" {
			terms = append(terms, `originalurl:("`+escapePhrase(v)+`")`)
		}
	}
	if len(terms) == 0 {
		return "", nil
	}
	q := url.Values{
		"q":      {strings.Join(terms, " OR ")},
		"fl[]":   {"identifier", "originalurl"},
		"sort[]": {"identifier asc"},
		"rows":   {strconv.Itoa(searchRows)},
		"output": {"json"},
	}
	seen := make(map[string]bool)
	total := -1
	ambiguous := false
	for page := 0; page < searchMaxPages; page++ {
		q.Set("page", strconv.Itoa(page+1))
		body, err := c.getJSON(ctx, c.archiveURL+"/advancedsearch.php?"+q.Encode())
		if err != nil {
			return "", err
		}
		result, err := c.parseSearch(body, page*searchRows, total)
		if err != nil {
			return "", err
		}
		total = result.total
		id, pageAmbiguous, err := matchSearchPage(result.docs, info, seen)
		if err != nil || id != "" {
			return id, err
		}
		ambiguous = ambiguous || pageAmbiguous
		if page*searchRows+len(result.docs) == total {
			if ambiguous {
				return "", fmt.Errorf("%w: ambiguous originalurl; cannot confirm video identity or absence", ErrSearch)
			}
			return "", nil
		}
	}
	return "", fmt.Errorf("%w: more than %d results; cannot confirm absence", ErrSearch, searchRows*searchMaxPages)
}

type searchDocument struct {
	Identifier  string          `json:"identifier"`
	OriginalURL json.RawMessage `json:"originalurl"`
}

type searchPage struct {
	total int
	docs  []searchDocument
}

func (c *Client) parseSearch(body []byte, start, previousTotal int) (searchPage, error) {
	// archive.org reports search failures (Elasticsearch outages, query
	// syntax errors) with HTTP 200 and {"error": "..."} instead of a
	// response; treating that as "no hits" would hide the failure.
	var res struct {
		Error    string `json:"error"`
		Response *struct {
			NumFound *int              `json:"numFound"`
			Start    *int              `json:"start"`
			Docs     *[]searchDocument `json:"docs"`
		} `json:"response"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return searchPage{}, fmt.Errorf("%w: %w", ErrSearch, err)
	}
	if res.Error != "" {
		return searchPage{}, fmt.Errorf("%w: %s", ErrSearch, c.redact(res.Error))
	}
	if res.Response == nil {
		return searchPage{}, fmt.Errorf("%w: answer has no response", ErrSearch)
	}
	r := res.Response
	if r.NumFound == nil || r.Start == nil || r.Docs == nil || *r.Start != start || *r.NumFound < start {
		return searchPage{}, fmt.Errorf("%w: inconsistent result count, page or missing documents", ErrSearch)
	}
	if previousTotal >= 0 && *r.NumFound != previousTotal {
		return searchPage{}, fmt.Errorf("%w: result count changed during pagination", ErrSearch)
	}
	if len(*r.Docs) != min(searchRows, *r.NumFound-start) {
		return searchPage{}, fmt.Errorf("%w: incomplete search page", ErrSearch)
	}
	return searchPage{total: *r.NumFound, docs: *r.Docs}, nil
}

func matchSearchPage(docs []searchDocument, info domain.Info, seen map[string]bool) (string, bool, error) {
	ambiguous := false
	for _, d := range docs {
		if strings.TrimSpace(d.Identifier) == "" || seen[d.Identifier] {
			return "", false, fmt.Errorf("%w: missing or duplicate item identifier", ErrSearch)
		}
		seen[d.Identifier] = true
		urls, err := stringOrList(d.OriginalURL)
		if err != nil {
			return "", false, fmt.Errorf("%w: invalid originalurl: %w", ErrSearch, err)
		}
		if len(urls) == 0 {
			ambiguous = true
		}
		for _, u := range urls {
			if strings.TrimSpace(u) == "" {
				ambiguous = true
				continue
			}
			match, uncertain := matchesVideo(u, info)
			if match {
				return d.Identifier, false, nil
			}
			ambiguous = ambiguous || uncertain
		}
	}
	return "", ambiguous, nil
}

// matchesVideo distinguishes a proven match from an ambiguous ID substring.
func matchesVideo(u string, info domain.Info) (bool, bool) {
	if info.WebpageURL != "" && u == info.WebpageURL {
		return true, false
	}
	if info.WebpageURL != "" && namesFiles(info.Extractor) {
		return sameSource(u, info), false
	}
	if info.ID == "" || !strings.Contains(u, info.ID) {
		return false, false
	}
	if info.WebpageURL != "" && !sameSite(u, info.WebpageURL) {
		return false, false
	}
	hit := parseOriginalURL(u)
	page := parseOriginalURL(info.WebpageURL)
	if hit == nil {
		return false, true
	}
	if page != nil && siteOf(u) != "youtube.com" && sameGenericURL(hit, page) {
		return true, false
	}
	if youtubeIdentityMatch(u, hit, page, info) {
		return true, false
	}
	return false, true
}

func sameGenericURL(hit, page *url.URL) bool {
	hitHost, pageHost := strings.ToLower(hit.Hostname()), strings.ToLower(page.Hostname())
	sameHost := hitHost == pageHost ||
		((hitHost == "vimeo.com" || hitHost == "www.vimeo.com") &&
			(pageHost == "vimeo.com" || pageHost == "www.vimeo.com"))
	return sameHost && hit.Scheme != "" && hit.Scheme == page.Scheme &&
		hit.EscapedPath() == page.EscapedPath() &&
		hit.RawQuery == page.RawQuery && hit.EscapedFragment() == page.EscapedFragment()
}

func youtubeIdentityMatch(raw string, hit, page *url.URL, info domain.Info) bool {
	youtubeContext := (page != nil && siteOf(info.WebpageURL) == "youtube.com") ||
		(info.WebpageURL == "" && strings.EqualFold(info.Extractor, "youtube"))
	return youtubeContext && siteOf(raw) == "youtube.com" && youtubeVideoID(hit) == info.ID
}

func parseOriginalURL(raw string) *url.URL {
	if raw == "" {
		return nil
	}
	if !strings.Contains(raw, "://") && !strings.HasPrefix(raw, "//") {
		raw = "//" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Port() != "" ||
		(u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	return u
}

func youtubeVideoID(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if host == "youtu.be" {
		if len(parts) == 1 {
			return parts[0]
		}
		return ""
	}
	if len(parts) == 2 && (parts[0] == "embed" || parts[0] == "shorts" || parts[0] == "live") {
		return parts[1]
	}
	if u.Path == "/watch" {
		q, err := url.ParseQuery(u.RawQuery)
		if err == nil && len(q["v"]) == 1 {
			return q["v"][0]
		}
	}
	return ""
}

// getJSON GETs u and returns the body of a 200 response. Each attempt,
// reading the answer included, is bounded by the request timeout; a stalled
// attempt is retried.
func (c *Client) getJSON(ctx context.Context, u string) ([]byte, error) {
	resp, err := c.doBuffered(ctx, c.requestTimeout, c.maxJSON+1, func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %w", u, c.readHTTPError(resp))
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(io.LimitReader(resp.Body, c.maxJSON+1)); err != nil {
		return nil, fmt.Errorf("GET %s: %w", u, err)
	}
	if int64(buf.Len()) > c.maxJSON {
		return nil, fmt.Errorf("GET %s: %w: larger than %d bytes", u, errAnswerTooLarge, c.maxJSON)
	}
	return buf.Bytes(), nil
}

// escapePhrase escapes a value for a quoted Lucene phrase.
func escapePhrase(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

// stringOrList decodes an optional JSON string or array of strings.
func stringOrList(raw json.RawMessage) ([]string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var one string
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, err
		}
		return []string{one}, nil
	}
	var values []json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	many := make([]string, 0, len(values))
	for _, value := range values {
		value = bytes.TrimSpace(value)
		if len(value) == 0 || value[0] != '"' {
			return nil, errors.New("originalurl array contains a non-string value")
		}
		if err := json.Unmarshal(value, &one); err != nil {
			return nil, err
		}
		many = append(many, one)
	}
	return many, nil
}

// sameSite reports whether two URLs point to the same site, treating www.,
// m., music. and YouTube's alternative hosts as equal.
func sameSite(a, b string) bool {
	ha, hb := siteOf(a), siteOf(b)
	return ha != "" && ha == hb
}

// siteOf returns the normalized host of a URL. originalurl values are
// sometimes stored without a scheme ("youtube.com/watch?v=…"); those are
// read as host/path when the first segment looks like a domain name.
func siteOf(raw string) string {
	schemeless := !strings.Contains(raw, "://")
	if schemeless && !strings.HasPrefix(raw, "//") {
		raw = "//" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	h := strings.ToLower(u.Hostname())
	if schemeless && !strings.Contains(h, ".") {
		return ""
	}
	for _, p := range []string{"www.", "m.", "music."} {
		h = strings.TrimPrefix(h, p)
	}
	switch h {
	case "youtu.be", "youtube-nocookie.com":
		return "youtube.com"
	}
	return h
}
