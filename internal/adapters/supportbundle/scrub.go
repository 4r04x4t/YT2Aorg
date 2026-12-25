// Package supportbundle packs what developers need to find a fault on somebody
// else's server into one file, without keys, logins, addresses and names.
//
// Three things protect the owner. Only named parts go in, so a file with an
// unexpected name cannot slip through. Everything that goes in is cleaned. And the
// finished file is searched for the real secrets of the server; when one is found,
// there is no bundle.
package supportbundle

import (
	"cmp"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Marks stand in the place of what was removed.
const (
	markSecret  = "<secret>"
	markPrivate = "<private>"
	markLeftOut = "<left out>"
)

const (
	// minSecret is the length from which a secret is searched for. A shorter one
	// would be found in ordinary words.
	minSecret = 4
	// minPrivate is the same for names and titles.
	minPrivate = 6
)

// Known is what must never leave the server.
type Known struct {
	// Secrets are keys, tokens, passwords and cookies.
	Secrets []string
	// Private are links, titles, names and addresses.
	Private []string
	// Numbers are the IDs of chats and users.
	Numbers []int64
}

// Scrubber cleans text. It counts what it removed.
type Scrubber struct {
	exact   *strings.Replacer
	secrets []string
	private []string
	numbers map[string]bool
	// Removed counts the removed secrets and private details.
	Removed int
}

// NewScrubber returns a scrubber for everything in known.
func NewScrubber(known Known) *Scrubber {
	s := &Scrubber{numbers: map[string]bool{}}
	for _, secret := range known.Secrets {
		if secret = strings.TrimSpace(secret); len(secret) >= minSecret {
			s.secrets = append(s.secrets, spellings(secret)...)
		}
	}
	for _, private := range known.Private {
		if private = strings.TrimSpace(private); len(private) >= minPrivate {
			s.private = append(s.private, private)
		}
	}
	for _, number := range known.Numbers {
		if number != 0 {
			s.numbers[strings.TrimPrefix(strconv.FormatInt(number, 10), "-")] = true
		}
	}
	s.secrets, s.private = longestFirst(s.secrets), longestFirst(s.private)
	pairs := make([]string, 0, 2*(len(s.secrets)+len(s.private)))
	for _, secret := range s.secrets {
		pairs = append(pairs, secret, markSecret)
	}
	for _, private := range s.private {
		pairs = append(pairs, private, markPrivate)
	}
	s.exact = strings.NewReplacer(pairs...)
	return s
}

// spellings are the forms in which a program may write a secret.
func spellings(secret string) []string {
	quoted := strconv.Quote(secret)
	raw := []byte(secret)
	return []string{
		secret, url.QueryEscape(secret), url.PathEscape(secret), quoted[1 : len(quoted)-1],
		hex.EncodeToString(raw), strings.ToUpper(hex.EncodeToString(raw)),
		base64.StdEncoding.EncodeToString(raw), base64.RawStdEncoding.EncodeToString(raw),
		base64.URLEncoding.EncodeToString(raw), base64.RawURLEncoding.EncodeToString(raw),
	}
}

func longestFirst(values []string) []string {
	slices.SortFunc(values, func(a, b string) int { return cmp.Or(cmp.Compare(len(b), len(a)), strings.Compare(a, b)) })
	return slices.Compact(values)
}

// rule removes what only its form gives away.
type rule struct {
	form *regexp.Regexp
	with string
}

var rules = []rule{
	{regexp.MustCompile(`\b\d{6,}:[A-Za-z0-9_-]{30,}`), markSecret}, // Telegram
	{regexp.MustCompile(`(?i)\b((?:proxy-)?authorization|set-cookie|cookie)(["']?\s*[:=]\s*).*`), "$1$2" + markSecret},
	{regexp.MustCompile(`(?i)\b([a-z0-9_-]*(?:password|passwd|secret|token|api_?key|access_?key|signature))(["']?\s*[:=]\s*["']?)[^\s"'&]+`), "$1$2" + markSecret},
	// An address keeps its host, which says which site or service was asked.
	{regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)(?:[^\s/?#"'<>]*@)?([^\s/?#"'<>]*)(?:[/?#][^\s"'<>]*)?`), "$1$2/…"},
	{regexp.MustCompile(`[\p{L}0-9._%+-]+@[\p{L}0-9-]+(?:\.[\p{L}0-9-]+)+`), "<e-mail>"},
	{regexp.MustCompile(`(/home/|/Users/)[^/\s"':]+`), "$1<user>"},
	// The names that yt-dlp and archive.org give a video.
	{regexp.MustCompile(`(\[[a-zA-Z][\w:+-]*\] )[\w-]{6,}:`), "$1<video>:"},
	{regexp.MustCompile(`\b(youtube|twitch)-[\w-]{6,}`), "$1-<video>"},
	{regexp.MustCompile(`(?i)(?:\b[0-9a-f]{1,4}:){3,}[0-9a-f:]*[0-9a-f]|\b[0-9a-f]{1,4}(?::[0-9a-f]{1,4})*::[0-9a-f:]*`), "<address>"},
}

var (
	ipv4RE   = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	opaqueRE = regexp.MustCompile(`[A-Za-z0-9_+/=-]{24,}`)
	digitsRE = regexp.MustCompile(`\d+`)
)

// longNumber is the length from which a number in a free text may be the ID of a chat.
const longNumber = 8

// Text cleans text of any kind.
func (s *Scrubber) Text(text string) string { return s.clean(text, true) }

// Figures cleans text in which long numbers are sizes and counts, such as the output of
// df. Known IDs are removed all the same.
func (s *Scrubber) Figures(text string) string { return s.clean(text, false) }

// clean removes everything known and everything that looks private. Long numbers stay
// where they are known to be a size or a count.
func (s *Scrubber) clean(text string, longNumbers bool) string {
	before := marks(text)
	text = s.exact.Replace(text)
	for _, r := range rules {
		text = r.form.ReplaceAllString(text, r.with)
	}
	text = ipv4RE.ReplaceAllStringFunc(text, func(address string) string {
		if strings.HasPrefix(address, "127.") || address == "0.0.0.0" {
			return address
		}
		return "<address>"
	})
	text = opaqueRE.ReplaceAllStringFunc(text, func(value string) string {
		if looksOpaque(value) {
			return markSecret
		}
		return value
	})
	text = s.withoutNumbers(text, longNumbers)
	s.Removed += max(marks(text)-before, 0)
	return text
}

// withoutNumbers removes the IDs of chats and users. A long number inside a word, such
// as the ID of a job, stays.
func (s *Scrubber) withoutNumbers(text string, longNumbers bool) string {
	var out strings.Builder
	end := 0
	for _, at := range digitsRE.FindAllStringIndex(text, -1) {
		number := text[at[0]:at[1]]
		inWord := at[0] > 0 && isLetter(text[at[0]-1]) || at[1] < len(text) && isLetter(text[at[1]])
		if s.numbers[number] || longNumbers && len(number) >= longNumber && !inWord {
			out.WriteString(text[end:at[0]] + "<number>")
			end = at[1]
		}
	}
	return out.String() + text[end:]
}

func isLetter(b byte) bool { return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' }

func marks(text string) int { return strings.Count(text, "<") + strings.Count(text, "/…") }

// looksOpaque tells a key from a path or a long word: it mixes small letters, capital
// letters and digits. The ID of a job has no capital letters.
func looksOpaque(value string) bool {
	return !strings.Contains(value, "/") && strings.ContainsAny(value, "0123456789") &&
		strings.ToLower(value) != value && strings.ToUpper(value) != value
}

// Leak names what is still in text, or returns "". It never returns the value itself.
func (s *Scrubber) Leak(text string) string {
	// A title such as "left out" is no leak in a mark.
	for _, mark := range []string{markSecret, markPrivate, markLeftOut} {
		text = strings.ReplaceAll(text, mark, "\x00")
	}
	for _, secret := range s.secrets {
		if strings.Contains(text, secret) {
			return fmt.Sprintf("a key, token, password or cookie of %d characters", len(secret))
		}
	}
	for _, private := range s.private {
		if strings.Contains(text, private) {
			return fmt.Sprintf("a private name, title or address of %d characters", len(private))
		}
	}
	for _, number := range digitsRE.FindAllString(text, -1) {
		if s.numbers[number] {
			return "the ID of a chat or user"
		}
	}
	return ""
}
