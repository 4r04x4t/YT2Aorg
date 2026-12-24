package metadata

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// pathKeys hold local file paths in yt-dlp's info.json; absolute paths are
// reduced to their base name.
var pathKeys = map[string]bool{
	"filename":          true,
	"_filename":         true,
	"filepath":          true,
	"infojson_filename": true,
	"__finaldir":        true,
}

// requestKeys hold parts of yt-dlp's download requests: cookies, the queries
// that authorize fragments and keys, request bodies, and a manifest with the
// addresses of its fragments. They only work in the downloader's session, so
// they are removed.
var requestKeys = map[string]bool{
	"cookies":                    true,
	"extra_param_to_segment_url": true,
	"extra_param_to_key_url":     true,
	"hls_media_playlist_data":    true,
	"request_data":               true,
	"rtmp_conn":                  true,
	"ws_url":                     true,
}

// textKeys hold text written by the publisher. A link in it is public and not
// the downloader's, so only IP addresses are replaced there.
var textKeys = map[string]bool{
	"title":       true,
	"fulltitle":   true,
	"alt_title":   true,
	"description": true,
	"text":        true,
	"tags":        true,
	"categories":  true,
}

var (
	// windowsAbsRE matches an absolute Windows path.
	windowsAbsRE = regexp.MustCompile(`^(?:[A-Za-z]:[\\/]|\\\\)`)
	// absoluteRE matches the start of an absolute or scheme-relative URL.
	absoluteRE = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9+.-]*:)?//`)
)

// Scrub removes private data from a raw yt-dlp info.json document (D32) and
// returns the cleaned JSON:
//
//   - media addresses (url, manifest_url, fragment_base_url, the path of a
//     fragment, …) that carry a query string or a signed path segment, or that
//     lead to a YouTube cache server, are emptied: they are temporary,
//     work as bearer links and hold the downloader's IP address, account or
//     session under names that differ from site to site. Plain ones are kept;
//   - every other link (webpage_url, original_url, thumbnails, …) loses only
//     its credentials, client addresses, signatures, tokens and share IDs. A
//     value of a page link that may be the video's ID is kept;
//   - any other literal IPv4 or IPv6 address in any string, plain or
//     percent-encoded, becomes 0.0.0.0 or ::, and so does the number after
//     ip=;
//   - request headers are limited to a few that hold no secret, and cookies
//     and the other request parts in requestKeys are removed;
//   - absolute local paths in filename, _filename, filepath, infojson_filename,
//     __finaldir and __files_to_move are reduced to their base names;
//   - the comments of viewers keep their text, names and IDs, see ScrubComment.
//
// Everything else is kept, numbers with their exact digits. Object keys are
// sorted, so the output is stable. Invalid JSON yields domain.ErrInvalidInfo.
//
// The video's ID names the item and its files, where nothing can be removed.
// When it repeats a secret of the link, which happens with direct links to
// signed media files, Scrub fails with domain.ErrUnsupportedURL and the video
// must not be uploaded.
func Scrub(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrInvalidInfo, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing data after JSON document", domain.ErrInvalidInfo)
	}

	if object, ok := doc.(map[string]any); ok {
		if err := checkNames(object); err != nil {
			return nil, err
		}
	}

	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(scrubValue("", doc)); err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrInvalidInfo, err)
	}
	return bytes.TrimSuffix(plainSeparators(out.Bytes()), []byte("\n")), nil
}

// checkNames fails when an ID in doc, which becomes the name of the public item
// and its files, repeats a secret of the page link. It also cleans
// webpage_url_basename, the last path segment of that link.
func checkNames(doc map[string]any) error {
	page, _ := doc["webpage_url"].(string)
	for _, key := range []string{"id", "display_id"} {
		if id, ok := doc[key].(string); ok && repeatsSecret(id, page) {
			return fmt.Errorf("%w: a direct link to a media file whose name would publish a signature, token or address;"+
				" use the address of the page that shows the video", domain.ErrUnsupportedURL)
		}
	}
	if doc["webpage_url_basename"] == pathBase(page) {
		doc["webpage_url_basename"] = pathBase(cleanLink(page))
	}
	return nil
}

// repeatsSecret reports whether id holds a part of the page link that is not
// published. yt-dlp's generic extractor uses the decoded text after the last
// slash of the link, up to its last dot, as the ID. Share IDs do not count:
// they only mean something to the site that made them.
func repeatsSecret(id, page string) bool {
	id, page = withoutShareIDs(id), withoutShareIDs(page)
	clean := cleanLink(page)
	if path, query, ok := strings.Cut(clean, "?"); ok {
		clean = path + "?" + scrubString(query)
	}
	return cleanLink(id) != id ||
		(strings.HasPrefix(lastSegment(page), id) && !strings.HasPrefix(lastSegment(clean), id))
}

// lastSegment returns the decoded text after the last slash of link, wherever
// that slash is.
func lastSegment(link string) string {
	link = strings.TrimRight(link, "/")
	return decodePercentOnce(link[strings.LastIndexByte(link, '/')+1:])
}

// pathBase returns the last path segment of link.
func pathBase(link string) string {
	_, _, path := splitLink(link)
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	path = strings.Trim(path, "/")
	return path[strings.LastIndexByte(path, '/')+1:]
}

// plainSeparators writes the characters U+2028 and U+2029, which Go's encoder
// always escapes, as themselves again, like yt-dlp does.
func plainSeparators(doc []byte) []byte {
	out := doc[:0]
	for i := 0; i < len(doc); i++ {
		if doc[i] != '\\' {
			out = append(out, doc[i])
			continue
		}
		switch rest := doc[i:]; {
		case bytes.HasPrefix(rest, []byte(`\u2028`)):
			out = append(out, "\u2028"...)
			i += 5
		case bytes.HasPrefix(rest, []byte(`\u2029`)):
			out = append(out, "\u2029"...)
			i += 5
		default: // any other escape, such as "\\\\", in one piece
			out = append(out, rest[:2]...)
			i++
		}
	}
	return out
}

// scrubValue cleans v, the value of key or an element of its list, recursively.
func scrubValue(key string, v any) any {
	switch v := v.(type) {
	case map[string]any:
		return scrubObject(key, v)
	case []any:
		for i, x := range v {
			v[i] = scrubValue(key, x)
		}
		return v
	case string:
		return scrubField(key, v)
	default:
		return v
	}
}

// scrubObject cleans m, the value of key or an element of its list.
func scrubObject(key string, m map[string]any) map[string]any {
	for k, x := range m {
		switch {
		case requestKeys[strings.ToLower(k)]:
			delete(m, k)
		case k == "comments" && key == "":
			m[k] = scrubComments(x)
		case strings.EqualFold(k, "http_headers"):
			if headers, ok := safeRequestHeaders(x); ok {
				m[k] = scrubValue(k, headers)
			} else {
				delete(m, k)
			}
		case k == "url" && key == "thumbnails":
			m[k] = scrubValue("thumbnail", x)
		case k == "url" && isLinkEntry(m):
			m[k] = scrubValue("webpage_url", x)
		case pathKeys[k]:
			m[k] = scrubValue(k, baseIfAbs(x))
		case k == "__files_to_move":
			m[k] = scrubValue(k, filesToMove(x))
		default:
			m[k] = scrubValue(k, x)
		}
	}
	return m
}

// isLinkEntry reports whether m is a playlist entry whose url is the link to
// another page, not a media address.
func isLinkEntry(m map[string]any) bool {
	return m["_type"] == "url" || m["_type"] == "url_transparent"
}

// scrubField cleans the string s found under key.
func scrubField(key, s string) string {
	switch {
	case mediaKeys[key] && isTemporaryMedia(s):
		return ""
	case key == "webpage_url_domain": // the host with user name and password
		s = strings.TrimPrefix(cleanLink("//"+s), "//")
	case isLinkKey(key):
		s = cleanLink(s)
	case !textKeys[key] && absoluteRE.MatchString(s): // an image or an unknown link
		s = cleanAddress(s, true)
	}
	return scrubString(s)
}

// isLinkKey reports whether key holds the link of a page, or an ID, which may
// be the last part of such a link with its query.
func isLinkKey(key string) bool {
	return strings.HasSuffix(key, "url") || key == "id" || strings.HasSuffix(key, "_id")
}

// safeRequestHeaders reduces an http_headers object to the headers that hold
// no secret. Extractors put access tokens and passwords into headers of any
// name, so every other header is dropped. ok is false when v is no object.
func safeRequestHeaders(v any) (headers map[string]any, ok bool) {
	headers, ok = v.(map[string]any)
	for name, value := range headers {
		switch strings.ToLower(name) {
		case "user-agent", "accept", "accept-language", "accept-encoding", "sec-fetch-mode":
			if _, isText := value.(string); !isText {
				delete(headers, name)
			}
		default:
			delete(headers, name)
		}
	}
	return headers, ok
}

// filesToMove reduces the paths of yt-dlp's __files_to_move, an object of
// temporary → final paths (or a list of paths), to base names.
func filesToMove(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			out[FileName(k)] = baseIfAbs(x)
		}
		return out
	case []any:
		for i, x := range v {
			v[i] = baseIfAbs(x)
		}
		return v
	default:
		return v
	}
}

// baseIfAbs returns the base name of an absolute or home-relative path and
// leaves every other value alone.
func baseIfAbs(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") || windowsAbsRE.MatchString(s) {
		return FileName(strings.TrimRight(s, `/\`))
	}
	return s
}
