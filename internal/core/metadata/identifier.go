package metadata

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// maxIdentifierLen is the longest identifier the Internet Archive accepts.
const maxIdentifierLen = 100

// Identifier returns the tubeup-compatible identifier of the item for info:
// sanitize(extractor + "-" + (display_id or id)), where sanitize replaces every
// character that is not a Unicode letter, digit, underscore or dash with "-"
// (Python's re.sub(r'[^\w-]', '-', s)).
//
// The result is byte for byte tubeup's for ASCII input. archive.org accepts
// only ASCII identifiers of at most 100 characters, so where tubeup's result
// would contain non-ASCII characters, the id is used instead of display_id;
// if that is still not ASCII, the remaining non-ASCII characters become "-".
// Identifiers longer than 100 characters are truncated.
//
// A running Twitch stream is the one other exception: its display_id is the name
// of the channel, which would be the same for every stream, so the number of the
// stream is used.
func Identifier(info domain.Info) string {
	name := info.DisplayID
	if name == "" || twitch.IsStream(info) {
		name = info.ID
	}
	id := sanitize(info.Extractor + "-" + name)
	if !isASCII(id) {
		id = toASCII(sanitize(info.Extractor + "-" + info.ID))
	}
	if len(id) > maxIdentifierLen {
		id = id[:maxIdentifierLen]
	}
	return id
}

// FileName returns the name a local file gets inside the item. Like tubeup
// (through the internetarchive library) this is the file's base name, e.g.
// "jNQXAC9IVRw.webm" for "/downloads/jNQXAC9IVRw.webm". Both "/" and "\" are
// treated as path separators so Windows paths work on every platform.
func FileName(path string) string {
	if i := strings.LastIndexAny(path, `/\`); i >= 0 {
		return path[i+1:]
	}
	return path
}

// sanitize mirrors Python's re.sub(r'[^\w-]', '-', s) for str patterns.
// Invalid UTF-8 bytes are replaced too.
func sanitize(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '-' || isWord(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// isWord reports whether Python's Unicode \w matches r: letters, numbers of
// any kind (str.isalnum) and the underscore.
func isWord(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// toASCII replaces every non-ASCII character with "-".
func toASCII(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < utf8.RuneSelf {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}
