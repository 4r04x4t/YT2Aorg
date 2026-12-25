package i18n

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func testFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys["locales/"+name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

func mustLoad(t *testing.T, files map[string]string) *Bundle {
	t.Helper()
	b, err := loadFS(testFS(files))
	if err != nil {
		t.Fatalf("loadFS() error = %v", err)
	}
	return b
}

func TestLoadFSErrors(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"no catalogs", map[string]string{"README.md": "x"}, "no catalog"},
		{"english missing", map[string]string{"hu.json": `{"a":"b"}`}, `"en"`},
		{"invalid json", map[string]string{"en.json": `{`}, "en.json"},
		{"non-string value", map[string]string{"en.json": `{"a":1}`}, "en.json"},
		{"empty key", map[string]string{"en.json": `{"":"x"}`}, "empty key"},
		{"bad language name", map[string]string{"en.json": `{}`, "Hu_x.json": `{}`}, "Hu_x"},
		{"bad language name with a topic", map[string]string{"en.json": `{}`, "Hu_x.jobs.json": `{}`}, "Hu_x"},
		{"key in two files", map[string]string{"en.json": `{"a.b":"1"}`, "en.jobs.json": `{"a.b":"2"}`}, "a.b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadFS(testFS(tt.files))
			if err == nil {
				t.Fatal("loadFS() error = nil, want error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("loadFS() error = %q, want it to mention %q", err, tt.want)
			}
		})
	}
}

func TestLoadFSIgnoresNonJSONFiles(t *testing.T) {
	b := mustLoad(t, map[string]string{"en.json": `{"a":"A"}`, "README.md": "notes"})
	if got := b.Languages(); !slices.Equal(got, []string{"en"}) {
		t.Fatalf("Languages() = %v, want [en]", got)
	}
}

// A language may be split by topic; its files form one catalog.
func TestLoadFSJoinsFilesOfOneLanguage(t *testing.T) {
	b := mustLoad(t, map[string]string{
		"en.json": `{"a":"A"}`, "en.jobs.json": `{"b":"B"}`, "hu.jobs.json": `{"b":"Bé"}`, "hu.json": `{"a":"Á"}`,
	})
	if got := b.Languages(); !slices.Equal(got, []string{"en", "hu"}) {
		t.Fatalf("Languages() = %v, want [en hu]", got)
	}
	for lang, want := range map[string]string{"en": "A B", "hu": "Á Bé"} {
		if got := b.T(lang, "a", nil) + " " + b.T(lang, "b", nil); got != want {
			t.Errorf("%s: messages = %q, want %q", lang, got, want)
		}
	}
}

func TestLoadFSMissingDirectory(t *testing.T) {
	if _, err := loadFS(fstest.MapFS{}); err == nil {
		t.Fatal("loadFS() on empty FS: error = nil, want error")
	}
}

func TestLanguagesSortedCopy(t *testing.T) {
	b := mustLoad(t, map[string]string{"hu.json": `{}`, "en.json": `{}`, "de.json": `{}`})
	got := b.Languages()
	if want := []string{"de", "en", "hu"}; !slices.Equal(got, want) {
		t.Fatalf("Languages() = %v, want %v", got, want)
	}
	got[0] = "xx"
	if b.Languages()[0] != "de" {
		t.Fatal("Languages() returned the internal slice")
	}
}

func TestT(t *testing.T) {
	b := mustLoad(t, map[string]string{
		"en.json": `{"greet":"Hello, {name}!","only.en":"English only","plain":"Plain","multi":"{a}+{a}={b} {missing} {} {bad-name} {unclosed"}`,
		"hu.json": `{"greet":"Szia, {name}!","plain":"Sima"}`,
	})
	args := map[string]string{"name": "Anna", "a": "1", "b": "2"}
	tests := []struct {
		name, lang, key string
		args            map[string]string
		want            string
	}{
		{"english", "en", "greet", args, "Hello, Anna!"},
		{"hungarian", "hu", "greet", args, "Szia, Anna!"},
		{"missing in hungarian falls back to english", "hu", "only.en", nil, "English only"},
		{"unknown language falls back to english", "fr", "plain", nil, "Plain"},
		{"empty language falls back to english", "", "plain", nil, "Plain"},
		{"missing everywhere returns key", "hu", "no.such.key", nil, "no.such.key"},
		{"nil args keep placeholders", "en", "greet", nil, "Hello, {name}!"},
		{"repeated, unknown and malformed placeholders", "en", "multi", args, "1+1=2 {missing} {} {bad-name} {unclosed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := b.T(tt.lang, tt.key, tt.args); got != tt.want {
				t.Fatalf("T(%q, %q) = %q, want %q", tt.lang, tt.key, got, tt.want)
			}
		})
	}
}

func TestTDoesNotExpandValues(t *testing.T) {
	b := mustLoad(t, map[string]string{"en.json": `{"k":"{a} {b}"}`})
	got := b.T("en", "k", map[string]string{"a": "{b}", "b": "x"})
	if got != "{b} x" {
		t.Fatalf("T() = %q, want %q (argument values must not be re-expanded)", got, "{b} x")
	}
}

func TestNilBundle(t *testing.T) {
	var b *Bundle
	if got := b.T("en", "k", nil); got != "k" {
		t.Fatalf("nil Bundle T() = %q, want key", got)
	}
	if got := b.N("en", "k", 2, nil); got != "k" {
		t.Fatalf("nil Bundle N() = %q, want key", got)
	}
	if got := b.Languages(); got != nil {
		t.Fatalf("nil Bundle Languages() = %v, want nil", got)
	}
}

func TestPlaceholders(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"none", nil},
		{"{a} and {b_2} and {a}", []string{"a", "b_2"}},
		{"{} {bad-name} {unclosed", nil},
		{"{{x}}", []string{"x"}},
	}
	for _, tt := range tests {
		if got := placeholders(tt.in); !slices.Equal(got, tt.want) {
			t.Errorf("placeholders(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}
