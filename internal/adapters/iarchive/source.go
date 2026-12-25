package iarchive

import (
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// maxIdentifierLen is the longest identifier the archive accepts; one of
	// this length may have been cut.
	maxIdentifierLen = 100
	// maxShownSource caps how much of a foreign originalurl an error quotes.
	maxShownSource = 200
)

// sharedIdentifier reports whether different videos can have identifier id:
// the ID is only a file name, or making the identifier lost characters (it
// was cut to the archive's limit, or the ID is not ASCII).
func sharedIdentifier(id string, info domain.Info) bool {
	return domain.NamedByFile(info.Extractor) || len(id) >= maxIdentifierLen || !isASCII(info.ID+info.DisplayID)
}

// sources returns the originalurl values of an item, or nothing when they are not
// text: then they prove nothing.
func (m itemMetadata) sources() []string {
	urls, err := stringOrList(m.Metadata.OriginalURL)
	if err != nil {
		return nil
	}
	return urls
}

// takenByOther returns the source of the item stored under id when it proves
// that the item holds a different video than info. It returns "" when the
// video matches and also when nothing is proven: the item has no usable
// originalurl, or id cannot belong to two videos. Older tubeup items carry
// many URL forms of one video, so the check stays limited to identifiers that
// are not unique.
func (m itemMetadata) takenByOther(id string, info domain.Info) string {
	if sourceKey(info.WebpageURL) == "" || !sharedIdentifier(id, info) {
		return ""
	}
	other := ""
	for _, u := range m.sources() {
		if strings.TrimSpace(u) == "" {
			continue
		}
		if sourceKey(u) == "" || sameSource(u, info) {
			return ""
		}
		other = u
	}
	return other
}

// identifierTaken is the error for an identifier used by another source.
func identifierTaken(id, source string, info domain.Info) error {
	if len(source) > maxShownSource {
		source = strings.ToValidUTF8(source[:maxShownSource], "") + "…"
	}
	return fmt.Errorf("%w: item %s holds %s, not %s", domain.ErrIdentifierTaken, id, source, info.WebpageURL)
}

// sameSource reports whether originalurl u is the video's page or the link it
// came from, or, when the ID is a real one, whether u contains all of it.
func sameSource(u string, info domain.Info) bool {
	key := sourceKey(u)
	for _, own := range []string{info.WebpageURL, info.OriginalURL} {
		if u == own || key != "" && key == sourceKey(own) {
			return true
		}
	}
	if domain.NamedByFile(info.Extractor) {
		return false
	}
	plain, err := url.PathUnescape(u)
	if err != nil {
		plain = u
	}
	for _, id := range []string{info.ID, info.DisplayID} {
		if id != "" && (strings.Contains(u, id) || strings.Contains(plain, id)) {
			return true
		}
	}
	return false
}

// sourceKey reduces a URL to what tells two sources apart: the host without
// "www." and default port, the path without a trailing slash, the query and
// the fragment. http and https count as the same. It is "" for anything that
// is not a web address; without a scheme, only a host with a dot is one.
func sourceKey(raw string) string {
	raw = strings.TrimSpace(raw)
	schemeless := !strings.Contains(raw, "://")
	if schemeless {
		raw = "https://" + strings.TrimPrefix(raw, "//")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") ||
		schemeless && !strings.Contains(u.Hostname(), ".") {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if port := u.Port(); port != "" && port != "80" && port != "443" {
		host += ":" + port
	}
	return host + strings.TrimRight(u.EscapedPath(), "/") + "?" + u.RawQuery + "#" + u.EscapedFragment()
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}
