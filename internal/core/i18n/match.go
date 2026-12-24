package i18n

import (
	"slices"
	"strconv"
	"strings"
)

// Supported returns the languages YT2Aorg ships a catalog for, sorted. It
// always equals Languages of the Bundle returned by Load.
func Supported() []string {
	return []string{"en", "hu"}
}

// Match picks the supported language for a Telegram language_code ("hu",
// "pt-br") or an HTTP Accept-Language header ("hu-HU,hu;q=0.9,en;q=0.8").
// Region subtags are ignored, entries are ranked by their q value (ties keep
// header order) and q=0 excludes a language. Anything unsupported, empty or
// malformed yields the fallback language "en".
func Match(acceptOrTelegramCode string) string {
	best, bestQ := Fallback, -1.0
	for entry := range strings.SplitSeq(acceptOrTelegramCode, ",") {
		lang, q, ok := parseEntry(entry)
		if !ok || q <= bestQ || !slices.Contains(Supported(), lang) {
			continue
		}
		best, bestQ = lang, q
	}
	return best
}

// parseEntry parses one Accept-Language entry such as "hu-HU;q=0.9" into its
// lowercase primary language subtag and q value. ok is false for an empty
// tag, an invalid q value or q = 0.
func parseEntry(entry string) (lang string, q float64, ok bool) {
	tag, params, _ := strings.Cut(entry, ";")
	tag = strings.ToLower(strings.TrimSpace(tag))
	lang, _, _ = strings.Cut(strings.ReplaceAll(tag, "_", "-"), "-")
	if lang == "" {
		return "", 0, false
	}
	q = 1
	for param := range strings.SplitSeq(params, ";") {
		name, value, _ := strings.Cut(strings.TrimSpace(param), "=")
		if !strings.EqualFold(name, "q") {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil || v < 0 || v > 1 {
			return "", 0, false
		}
		q = v
	}
	return lang, q, q > 0
}
