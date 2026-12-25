package i18n

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// Fallback is the language used when a message is missing in the requested
// language. Its catalog must exist and is the reference for all others.
const Fallback = "en"

// catalogDir is the directory that holds the catalog files inside the file
// system passed to loadFS.
const catalogDir = "locales"

// Bundle holds the loaded message catalogs. It is read-only after loading and
// safe for concurrent use.
type Bundle struct {
	catalogs  map[string]map[string]string
	languages []string
}

// loadFS reads every locales/<lang>.json and locales/<lang>.<topic>.json file of
// fsys into a Bundle. The files of one language form one catalog.
func loadFS(fsys fs.FS) (*Bundle, error) {
	entries, err := fs.ReadDir(fsys, catalogDir)
	if err != nil {
		return nil, fmt.Errorf("i18n: read catalogs: %w", err)
	}
	b := &Bundle{catalogs: make(map[string]map[string]string)}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || path.Ext(name) != ".json" {
			continue
		}
		lang, _, _ := strings.Cut(strings.TrimSuffix(name, ".json"), ".")
		if !validLanguage(lang) {
			return nil, fmt.Errorf("i18n: catalog %s: invalid language tag %q", name, lang)
		}
		catalog, err := readCatalog(fsys, name)
		if err != nil {
			return nil, err
		}
		if err := b.add(lang, name, catalog); err != nil {
			return nil, err
		}
	}
	if len(b.catalogs) == 0 {
		return nil, errors.New("i18n: no catalog found")
	}
	if _, ok := b.catalogs[Fallback]; !ok {
		return nil, fmt.Errorf("i18n: fallback catalog %q missing", Fallback)
	}
	slices.Sort(b.languages)
	return b, nil
}

// add joins the messages of one catalog file to those of lang.
func (b *Bundle) add(lang, name string, messages map[string]string) error {
	catalog, known := b.catalogs[lang]
	if !known {
		b.catalogs[lang] = messages
		b.languages = append(b.languages, lang)
		return nil
	}
	for key, message := range messages {
		if _, ok := catalog[key]; ok {
			return fmt.Errorf("i18n: catalog %s: key %s is already in another file of %s", name, key, lang)
		}
		catalog[key] = message
	}
	return nil
}

// readCatalog parses one flat key → message JSON object.
func readCatalog(fsys fs.FS, name string) (map[string]string, error) {
	data, err := fs.ReadFile(fsys, path.Join(catalogDir, name))
	if err != nil {
		return nil, fmt.Errorf("i18n: read catalog %s: %w", name, err)
	}
	var catalog map[string]string
	if err := json.Unmarshal(data, &catalog); err != nil {
		return nil, fmt.Errorf("i18n: parse catalog %s: %w", name, err)
	}
	if _, ok := catalog[""]; ok {
		return nil, fmt.Errorf("i18n: catalog %s: empty key", name)
	}
	return catalog, nil
}

// validLanguage reports whether s is a lowercase language tag such as "en",
// "hu" or "pt-br".
func validLanguage(s string) bool {
	primary, region, hasRegion := strings.Cut(s, "-")
	if len(primary) < 2 || len(primary) > 3 || !allIn(primary, isLower) {
		return false
	}
	if !hasRegion {
		return true
	}
	return len(region) >= 2 && len(region) <= 8 && allIn(region, func(r rune) bool {
		return isLower(r) || isDigit(r)
	})
}

// Languages returns the languages that have a catalog, sorted.
func (b *Bundle) Languages() []string {
	if b == nil {
		return nil
	}
	return slices.Clone(b.languages)
}

// T returns the message for key in lang with its {name} placeholders
// replaced by args. A key missing in lang falls back to English; a key missing
// in English is returned unchanged. Placeholders without an argument are kept
// as written, and argument values are inserted verbatim (never re-expanded).
func (b *Bundle) T(lang, key string, args map[string]string) string {
	msg, ok := b.lookup(lang, key)
	if !ok {
		return key
	}
	return format(msg, args)
}

// lookup finds key in lang, then in the fallback language.
func (b *Bundle) lookup(lang, key string) (string, bool) {
	if b == nil {
		return "", false
	}
	if msg, ok := b.catalogs[lang][key]; ok {
		return msg, true
	}
	msg, ok := b.catalogs[Fallback][key]
	return msg, ok
}

// format replaces every well-formed {name} placeholder of msg that has an
// argument. Everything else is copied unchanged.
func format(msg string, args map[string]string) string {
	if len(args) == 0 || !strings.Contains(msg, "{") {
		return msg
	}
	var sb strings.Builder
	sb.Grow(len(msg))
	for {
		start, end, name := nextPlaceholder(msg)
		if start < 0 {
			sb.WriteString(msg)
			return sb.String()
		}
		sb.WriteString(msg[:start])
		if v, ok := args[name]; ok {
			sb.WriteString(v)
		} else {
			sb.WriteString(msg[start:end])
		}
		msg = msg[end:]
	}
}

// placeholders returns the distinct placeholder names of msg in order of
// first appearance.
func placeholders(msg string) []string {
	var names []string
	for {
		start, end, name := nextPlaceholder(msg)
		if start < 0 {
			return names
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
		msg = msg[end:]
	}
}

// nextPlaceholder finds the first well-formed placeholder {name} in s, where
// name is one or more ASCII letters, digits or underscores. It returns the
// byte range of the whole placeholder and the name, or start = -1.
func nextPlaceholder(s string) (start, end int, name string) {
	offset := 0
	for {
		open := strings.IndexByte(s[offset:], '{')
		if open < 0 {
			return -1, -1, ""
		}
		open += offset
		closing := strings.IndexByte(s[open+1:], '}')
		if closing < 0 {
			return -1, -1, ""
		}
		closing += open + 1
		candidate := s[open+1 : closing]
		if candidate != "" && allIn(candidate, isNameRune) {
			return open, closing + 1, candidate
		}
		offset = open + 1
	}
}

func isLower(r rune) bool { return r >= 'a' && r <= 'z' }

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

func isNameRune(r rune) bool {
	return isLower(r) || (r >= 'A' && r <= 'Z') || isDigit(r) || r == '_'
}

// allIn reports whether every rune of s satisfies ok.
func allIn(s string, ok func(rune) bool) bool {
	for _, r := range s {
		if !ok(r) {
			return false
		}
	}
	return true
}
