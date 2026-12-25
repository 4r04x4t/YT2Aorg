package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func mustNotebooks(t *testing.T) map[string][]byte {
	t.Helper()
	files, err := notebooks(newestRelease())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 2 || files["YT2Aorg.ipynb"] == nil || files["YT2Aorg.hu.ipynb"] == nil {
		t.Fatalf("notebooks: %v", slices.Collect(maps.Keys(files)))
	}
	return files
}

// People open the files of the repository in Colab, so these must be current.
func TestNotebooksAreUpToDate(t *testing.T) {
	const dir = ".."
	files := mustNotebooks(t)
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- a file of this repository
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("deploy/colab/%s is out of date (%v). Run: go run ./deploy/colab/notebook", name, err)
		}
	}
	found, err := filepath.Glob(filepath.Join(dir, "*.ipynb"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range found {
		if files[filepath.Base(path)] == nil {
			t.Errorf("deploy/colab/%s has no source", filepath.Base(path))
		}
	}
}

func TestNotebooksKeepNothingPrivate(t *testing.T) {
	for name, content := range mustNotebooks(t) {
		var book struct {
			Metadata struct {
				Colab map[string]any `json:"colab"`
			} `json:"metadata"`
			Cells []struct {
				Type    string   `json:"cell_type"`
				Outputs []any    `json:"outputs"`
				Source  []string `json:"source"`
			} `json:"cells"`
		}
		if err := json.Unmarshal(content, &book); err != nil {
			t.Fatal(err)
		}
		if book.Metadata.Colab["private_outputs"] != true {
			t.Errorf("%s: outputs would be saved with the notebook", name)
		}
		if whole := string(content); !strings.Contains(whole, `YT2AORG_PLATFORM`) {
			t.Errorf("%s: the program is not told that it runs on Colab, where it must refuse every proxy", name)
		}
		for i, cell := range book.Cells {
			source := strings.Join(cell.Source, "")
			if len(cell.Outputs) > 0 || strings.Contains(source, "[[") {
				t.Errorf("%s: cell %d has outputs or an unfilled text", name, i)
			}
			// Google's rules; see docs/deploy/colab.md.
			for _, forbidden := range []string{"ngrok", "cloudflared", "serve_kernel_port", "proxyPort", `"serve"`, `"worker"`, "--proxy", "sshd"} {
				if strings.Contains(source, forbidden) {
					t.Errorf("%s: cell %d contains %s", name, i, forbidden)
				}
			}
		}
	}
}

var argument = regexp.MustCompile(`\{[a-z]+\}`)

// Every language has every text with the same arguments, and no text is unused.
func TestTextsAreComplete(t *testing.T) {
	english, err := texts("en")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{"language": true}
	cells, err := fs.Glob(sources, "cells/*")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range cells {
		raw, err := sources.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range placeholder.FindAllSubmatch(raw, -1) {
			if key := string(match[1]); !strings.HasPrefix(key, "default.") { // these are no texts
				used[key] = true
			}
		}
	}
	if want, got := slices.Sorted(maps.Keys(used)), slices.Sorted(maps.Keys(english)); !slices.Equal(want, got) {
		t.Errorf("the cells use %v\nen.json has %v", want, got)
	}
	files, err := fs.Glob(sources, "text/*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		language := strings.TrimSuffix(filepath.Base(file), ".json")
		translated, err := texts(language)
		if err != nil {
			t.Fatal(err)
		}
		if want, got := slices.Sorted(maps.Keys(english)), slices.Sorted(maps.Keys(translated)); !slices.Equal(want, got) {
			t.Errorf("%s has the keys %v, want %v", file, got, want)
		}
		for key, text := range translated {
			want, got := argument.FindAllString(english[key], -1), argument.FindAllString(text, -1)
			slices.Sort(want)
			slices.Sort(got)
			if text == "" || !slices.Equal(slices.Compact(want), slices.Compact(got)) {
				t.Errorf("%s: %s has the arguments %v, want %v", file, key, got, want)
			}
		}
	}
}

func TestFill(t *testing.T) {
	texts := map[string]string{"a": `say "hi" & <go>`, "b": "one\ntwo"}
	for _, tt := range []struct {
		line, want string
		code       bool
	}{
		{"# @title [[a]]", `# @title say "hi" & <go>`, true},
		{"    print([[a]])  # [[a]]", `    print("say \"hi\" & <go>")  # "say \"hi\" & <go>"`, true},
		{"x = 1  # @param {placeholder:\"[[a]]\"}", "x = 1  # @param {placeholder:\"say \"hi\" & <go>\"}", true},
		{"print([[b]])", `print("one\ntwo")`, true},
		{"# [[a]]", `# say "hi" & <go>`, false},
		{"no [[Text]] here", "no [[Text]] here", false},
	} {
		if got, err := fill(tt.line, texts, tt.code); err != nil || got != tt.want {
			t.Errorf("fill(%q) = %q, %v; want %q", tt.line, got, err, tt.want)
		}
	}
	for _, line := range []string{"[[missing]]", "# @markdown [[b]]"} {
		if got, err := fill(line, texts, true); err == nil {
			t.Errorf("fill(%q) = %q without an error", line, got)
		}
	}
}
