package metadata

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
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

// pyStr returns Python's str(v) for scalar JSON values. Lists and objects,
// which tubeup never formats in practice, are rendered as JSON.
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
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(b)
	}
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
