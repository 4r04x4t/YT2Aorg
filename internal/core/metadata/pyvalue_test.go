package metadata

import (
	"encoding/json"
	"testing"
)

// The expected values come from CPython 3's repr() and '%s' % value.
func TestPyStrContainers(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want string
	}{
		{"empty list", []any{}, "[]"},
		{"empty dict", map[string]any{}, "{}"},
		{"string with apostrophe", []any{"it's"}, `["it's"]`},
		{"string with both quotes", []any{"a'\"b"}, `['a\'"b']`},
		{"backslash", []any{`a\b`}, `['a\\b']`},
		{"double quote only", []any{`"`}, `['"']`},
		{"empty string", []any{""}, `['']`},
		{"control characters", []any{"\x01\x7f\t\r\n"}, `['\x01\x7f\t\r\n']`},
		{"latin-1 printable and not", []any{"\xc3\xa9\xc2\xa0\xc2\xad"}, `['é\xa0\xad']`},
		{"format and private use", []any{"\xe2\x80\x8b\xee\x80\x80"}, `['\` + "u200b" + `\` + "ue000']"},
		{"astral private use and emoji", []any{"\U000f0000😀"}, `['\U000f0000😀']`},
		{"C1 and line separator", []any{"\xc2\x85\xe2\x80\xa8"}, `['\x85\` + "u2028']"},
		{"scalars", []any{json.Number("1"), nil, false, json.Number("2.50")}, "[1, None, False, 2.5]"},
		{"nested", []any{[]any{"a"}, map[string]any{"b": []any{}}}, "[['a'], {'b': []}]"},
		{"dict keys sorted", map[string]any{"z": json.Number("1"), "a": "x"}, "{'a': 'x', 'z': 1}"},
		{"dict key quoting", map[string]any{"it's": true}, `{"it's": True}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pyStr(tt.in); got != tt.want {
				t.Errorf("pyStr(%#v) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestPyStrOtherType(t *testing.T) {
	// Values from encoding/json are never of another type; such a value is
	// formatted with fmt's %v.
	if got := pyStr(3); got != "3" {
		t.Errorf("pyStr(3) = %q", got)
	}
}
