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

// searchRows is how many search hits Find inspects.
const searchRows = 50

// itemMetadata is the part of a Metadata API document the client uses.
type itemMetadata struct {
	Files []iaFile `json:"files"`
}

// iaFile is one entry of an item's file list.
type iaFile struct {
	Name   string    `json:"name"`
	Size   flexInt64 `json:"size"`
	MD5    string    `json:"md5"`
	Format string    `json:"format"`
}

// flexInt64 decodes a number that archive.org sends either as a JSON number
// or as a string.
type flexInt64 int64

// UnmarshalJSON accepts 12, "12", "" and null.
func (n *flexInt64) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("size %s: %w", b, err)
	}
	*n = flexInt64(v)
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
func (c *Client) Find(ctx context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	if c.identifier == nil {
		return domain.ExistingItem{}, false, ErrNoIdentifier
	}
	if id := c.identifier(info); id != "" {
		md, found, err := c.metadata(ctx, id)
		if err != nil || found {
			return c.existing(id, md), found, err
		}
	}
	id, err := c.search(ctx, info)
	if err != nil || id == "" {
		return domain.ExistingItem{}, false, err
	}
	md, _, err := c.metadata(ctx, id)
	if err != nil {
		return domain.ExistingItem{}, false, err
	}
	return c.existing(id, md), true, nil
}

// RemoteFiles returns the files and checksums currently listed by the
// Metadata API for identifier.
func (c *Client) RemoteFiles(
	ctx context.Context,
	identifier string,
) ([]domain.RemoteFile, bool, error) {
	metadata, found, err := c.metadata(ctx, identifier)
	if err != nil || !found {
		return nil, found, err
	}
	files := make([]domain.RemoteFile, len(metadata.Files))
	for i, file := range metadata.Files {
		files[i] = domain.RemoteFile{
			Name: file.Name,
			Size: int64(file.Size),
			MD5:  strings.ToLower(file.MD5),
		}
	}
	return files, true, nil
}

func (c *Client) existing(id string, md itemMetadata) domain.ExistingItem {
	return domain.ExistingItem{
		Identifier: id,
		URL:        c.archiveURL + "/details/" + id,
		HasMedia:   md.hasMedia(),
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
	if bytes.Equal(bytes.TrimSpace(body), []byte("{}")) {
		return md, false, nil
	}
	if err := json.Unmarshal(body, &md); err != nil {
		return itemMetadata{}, false, fmt.Errorf("metadata of %s: %w", id, err)
	}
	return md, true, nil
}

// search returns the identifier of the first item whose originalurl matches
// the video (see matchesVideo), or "" when there is none.
func (c *Client) search(ctx context.Context, info domain.Info) (string, error) {
	var terms []string
	for _, v := range []string{info.WebpageURL, info.ID} {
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
		"rows":   {strconv.Itoa(searchRows)},
		"output": {"json"},
	}
	body, err := c.getJSON(ctx, c.archiveURL+"/advancedsearch.php?"+q.Encode())
	if err != nil {
		return "", err
	}
	// archive.org reports search failures (Elasticsearch outages, query
	// syntax errors) with HTTP 200 and {"error": "..."} instead of a
	// response; treating that as "no hits" would hide the failure.
	var res struct {
		Error    string `json:"error"`
		Response *struct {
			Docs []struct {
				Identifier  string          `json:"identifier"`
				OriginalURL json.RawMessage `json:"originalurl"`
			} `json:"docs"`
		} `json:"response"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return "", fmt.Errorf("%w: %w", ErrSearch, err)
	}
	if res.Error != "" {
		return "", fmt.Errorf("%w: %s", ErrSearch, c.redact(res.Error))
	}
	if res.Response == nil {
		return "", fmt.Errorf("%w: answer has no response", ErrSearch)
	}
	for _, d := range res.Response.Docs {
		for _, u := range stringOrList(d.OriginalURL) {
			if matchesVideo(u, info) {
				return d.Identifier, nil
			}
		}
	}
	return "", nil
}

// matchesVideo reports whether an originalurl search hit is info's video:
// the page URL itself, or a URL containing the video ID. The phrase query
// also matches short IDs inside unrelated URLs, so when the page URL is
// known the hit must be on the same site; without a page URL any hit on the
// ID counts.
func matchesVideo(u string, info domain.Info) bool {
	if info.WebpageURL != "" && u == info.WebpageURL {
		return true
	}
	if info.ID == "" || !strings.Contains(u, info.ID) {
		return false
	}
	return info.WebpageURL == "" || sameSite(u, info.WebpageURL)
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
		return nil, fmt.Errorf("GET %s: answer larger than %d bytes", u, c.maxJSON)
	}
	return buf.Bytes(), nil
}

// escapePhrase escapes a value for a quoted Lucene phrase.
func escapePhrase(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

// stringOrList decodes a JSON string or array of strings.
func stringOrList(raw json.RawMessage) []string {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}
	}
	var many []string
	_ = json.Unmarshal(raw, &many)
	return many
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
