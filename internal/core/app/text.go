package app

import (
	"strings"
	"unicode"
)

// maxTitleRunes bounds a title that a site chose.
const maxTitleRunes = 300

// CleanText makes text from a video site safe to store and to show on one line:
// control characters become blanks, characters that change the direction of the
// text or are invisible disappear, and the rest is cut after limit characters.
func CleanText(text string, limit int) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case invisible(r):
			return -1
		case unicode.IsControl(r) || r == '\u2028' || r == '\u2029':
			return ' '
		default:
			return r
		}
	}, strings.ToValidUTF8(text, "\uFFFD"))
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit])
	}
	return text
}

// CleanTitle is CleanText for the title of a video.
func CleanTitle(title string) string { return CleanText(title, maxTitleRunes) }

// invisible reports direction controls and zero-width characters.
func invisible(r rune) bool {
	return r >= 0x200b && r <= 0x200f || r >= 0x202a && r <= 0x202e ||
		r >= 0x2060 && r <= 0x206f || r == 0x061c || r == 0xfeff
}
