package metadata

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// The functions in this file reproduce how tubeup's Python code treats JSON
// values: '%s' % value formatting, truthiness and iteration. Values come from
// encoding/json with UseNumber, so numbers keep their literal text.

// decodeObject decodes raw as a JSON object, keeping numbers as json.Number.
// ok is false when raw is not a JSON object.
func decodeObject(raw []byte) (m map[string]any, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

// pyStr returns Python's str(v), which is what '%s' % v gives, for a JSON
// value. One deviation: Python prints an object's keys in document order,
// but a Go map has lost it, so keys are printed sorted.
func pyStr(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case nil:
		return "None"
	case bool:
		if v {
			return "True"
		}
		return "False"
	case json.Number:
		return pyNumber(v)
	case []any, map[string]any:
		var b strings.Builder
		writePyRepr(&b, v)
		return b.String()
	default:
		return fmt.Sprint(v)
	}
}

// writePyRepr writes Python's repr(v) of a JSON value to b.
func writePyRepr(b *strings.Builder, v any) {
	switch v := v.(type) {
	case string:
		writePyStrRepr(b, v)
	case []any:
		b.WriteByte('[')
		for i, x := range v {
			if i > 0 {
				b.WriteString(", ")
			}
			writePyRepr(b, x)
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteString(", ")
			}
			writePyStrRepr(b, k)
			b.WriteString(": ")
			writePyRepr(b, v[k])
		}
		b.WriteByte('}')
	default:
		b.WriteString(pyStr(v))
	}
}

// pyShortEscapes are the escapes repr uses instead of \xNN.
var pyShortEscapes = map[rune]string{'\\': `\\`, '\t': `\t`, '\n': `\n`, '\r': `\r`}

// writePyStrRepr writes Python 3's repr(s): single quotes unless s holds a
// single quote and no double quote, and escapes for backslashes, the quote,
// \t \n \r and every character Python's str.isprintable rejects.
func writePyStrRepr(b *strings.Builder, s string) {
	quote := byte('\'')
	if strings.IndexByte(s, '\'') >= 0 && strings.IndexByte(s, '"') < 0 {
		quote = '"'
	}
	b.WriteByte(quote)
	for _, r := range s {
		esc, short := pyShortEscapes[r]
		switch {
		case r == rune(quote):
			b.WriteByte('\\')
			b.WriteRune(r)
		case short:
			b.WriteString(esc)
		case unicode.IsPrint(r):
			b.WriteRune(r)
		case r <= 0xff:
			fmt.Fprintf(b, `\x%02x`, r)
		case r <= 0xffff:
			fmt.Fprintf(b, `\u%04x`, r)
		default:
			fmt.Fprintf(b, `\U%08x`, r)
		}
	}
	b.WriteByte(quote)
}

// pyNumber formats a JSON number like Python's json module would load and
// str() it: integers unchanged, floats with repr's shortest round-trip form.
func pyNumber(n json.Number) string {
	s := n.String()
	if !strings.ContainsAny(s, ".eE") {
		return s
	}
	f, err := n.Float64()
	if err != nil {
		return s
	}
	exp := strconv.FormatFloat(f, 'e', -1, 64)
	e, _ := strconv.Atoi(exp[strings.IndexByte(exp, 'e')+1:])
	if e < -4 || e >= 16 {
		return exp
	}
	out := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(out, ".") {
		out += ".0"
	}
	return out
}

// truthy reports Python's bool(v).
func truthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case string:
		return v != ""
	case bool:
		return v
	case json.Number:
		f, err := v.Float64()
		return err != nil || f != 0
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	default:
		return true
	}
}

// pyIter returns the items "for x in v" yields for a list or a string (one
// item per character, a tubeup quirk). ok is false for every other value:
// null and numbers make tubeup catch a TypeError and skip the field, and
// objects, which Python would iterate by key, never occur in practice.
func pyIter(v any) (items []any, ok bool) {
	switch v := v.(type) {
	case []any:
		return v, true
	case string:
		for _, r := range v {
			items = append(items, string(r))
		}
		return items, true
	default:
		return nil, false
	}
}
