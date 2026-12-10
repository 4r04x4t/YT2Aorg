package i18n

import (
	"maps"
	"strconv"
)

// Plural categories (CLDR names) used as key suffixes.
const (
	pluralOne   = "one"
	pluralOther = "other"
)

// CountArg is the argument name N sets to the count unless the caller
// already passes it.
const CountArg = "count"

// N returns the plural form of key for the count n in lang: it looks up
// key + ".one" or key + ".other" according to the language's plural rule,
// uses ".other" when the chosen form is missing, and falls back to English
// like T. The placeholder {count} is set to n unless args contains "count".
// When no form exists in any language, key is returned unchanged.
func (b *Bundle) N(lang, key string, n int, args map[string]string) string {
	msg, ok := b.pluralLookup(lang, key, n)
	if !ok {
		return key
	}
	if _, set := args[CountArg]; !set {
		withCount := make(map[string]string, len(args)+1)
		maps.Copy(withCount, args)
		withCount[CountArg] = strconv.Itoa(n)
		args = withCount
	}
	return format(msg, args)
}

// pluralLookup tries the plural form, then ".other", first in lang and then
// in the fallback language.
func (b *Bundle) pluralLookup(lang, key string, n int) (string, bool) {
	if b == nil {
		return "", false
	}
	for _, l := range []string{lang, Fallback} {
		catalog := b.catalogs[l]
		if msg, ok := catalog[key+"."+pluralCategory(l, n)]; ok {
			return msg, true
		}
		if msg, ok := catalog[key+"."+pluralOther]; ok {
			return msg, true
		}
	}
	return "", false
}

// pluralCategory returns the CLDR plural category of the integer n in lang.
// English and Hungarian (and the default for other languages) use "one" for
// exactly 1 and "other" for everything else. Languages with more categories
// add their rule here together with their catalog.
func pluralCategory(_ string, n int) string {
	if n == 1 || n == -1 {
		return pluralOne
	}
	return pluralOther
}
