// Command notebook writes the Google Colab notebooks of YT2Aorg, one for each
// language, from one source:
//
//   - cells/*.md and cells/*.py are the cells in the order of their names.
//     [[key]] stands for a text. In code it becomes a string literal, and in
//     Markdown and in comments, where Colab reads titles and explanations, the
//     bare text.
//   - text/<language>.json holds the texts.
//
// Run it after every change, from the root of the repository:
//
//	go run ./deploy/colab/notebook
//
// With -build DIR it makes a folder that needs no release, see build.go:
//
//	go run ./deploy/colab/notebook -build DIR
//
// To add a language, copy text/en.json, translate it and run the command.
package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

//go:embed cells text guide
var sources embed.FS

// notebook is a Jupyter notebook in the form that Colab writes.
type notebook struct {
	Format      int            `json:"nbformat"`
	FormatMinor int            `json:"nbformat_minor"`
	Metadata    map[string]any `json:"metadata"`
	Cells       []cell         `json:"cells"`
}

type cell struct {
	Type     string         `json:"cell_type"`
	ID       string         `json:"id"`
	Metadata map[string]any `json:"metadata"`
	Source   []string       `json:"source"`
	// The next two are for code only.
	ExecutionCount *json.RawMessage `json:"execution_count,omitempty"`
	Outputs        *[]any           `json:"outputs,omitempty"`
}

func main() {
	dir := flag.String("dir", "deploy/colab", "where the notebooks go")
	build := flag.String("build", "", "make a folder with the program, its checksum, the notebooks and a guide here instead")
	program := flag.String("program", "", "with -build: take this program instead of building one")
	flag.Parse()
	var err error
	if *build != "" {
		err = buildFolder(*build, *program)
	} else {
		err = writeNotebooks(*dir)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "notebook:", err)
		os.Exit(1)
	}
}

func writeNotebooks(dir string) error {
	files, err := notebooks(newestRelease())
	if err != nil {
		return err
	}
	return writeFiles(dir, files)
}

func writeFiles(dir string, files map[string][]byte) error {
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o644); err != nil { // #nosec G306 -- published files
			return err
		}
	}
	return nil
}

// installed is what the form of step 1 says when nobody has changed it.
type installed struct {
	// version is a choice of the field, and checksum the SHA-256 of a program that
	// comes as a file.
	version, checksum string
}

// newestRelease is for the notebooks that people open from GitHub.
func newestRelease() installed { return installed{version: "newest"} }

// notebooks returns the content of every notebook by its file name.
func notebooks(program installed) (map[string][]byte, error) {
	texts, err := fs.Glob(sources, "text/*.json")
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, name := range texts {
		language := strings.TrimSuffix(path.Base(name), ".json")
		content, err := render(language, program)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		files[fileName(language)] = content
	}
	return files, nil
}

func fileName(language string) string {
	if language == "en" {
		return "YT2Aorg.ipynb"
	}
	return "YT2Aorg." + language + ".ipynb"
}

func texts(language string) (map[string]string, error) {
	raw, err := sources.ReadFile("text/" + language + ".json")
	if err != nil {
		return nil, err
	}
	var found map[string]string
	if err := json.Unmarshal(raw, &found); err != nil {
		return nil, err
	}
	found["language"] = language
	found["stops"], err = stopTexts(language)
	return found, err
}

func render(language string, program installed) ([]byte, error) {
	texts, err := texts(language)
	if err != nil {
		return nil, err
	}
	texts["default.version"], texts["default.checksum"] = program.version, program.checksum
	book := notebook{
		Format: 4, FormatMinor: 5,
		Metadata: map[string]any{
			// private_outputs is the setting "Omit code cell output when saving
			// this notebook".
			"colab":         map[string]any{"name": fileName(language), "private_outputs": true, "provenance": []any{}},
			"kernelspec":    map[string]any{"name": "python3", "display_name": "Python 3"},
			"language_info": map[string]any{"name": "python"},
		},
	}
	cells, err := fs.Glob(sources, "cells/*")
	if err != nil {
		return nil, err
	}
	slices.Sort(cells)
	for _, name := range cells {
		next, err := renderCell(name, texts)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		book.Cells = append(book.Cells, next)
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", " ")
	err = encoder.Encode(book)
	return out.Bytes(), err
}

// placeholder matches [[key]].
var placeholder = regexp.MustCompile(`\[\[([a-z_.]+)\]\]`)

func renderCell(name string, texts map[string]string) (cell, error) {
	raw, err := sources.ReadFile(name)
	if err != nil {
		return cell{}, err
	}
	extension := path.Ext(name)
	_, id, _ := strings.Cut(strings.TrimSuffix(path.Base(name), extension), "_")
	result := cell{Type: "markdown", ID: id, Metadata: map[string]any{}}
	code := extension == ".py"
	if code {
		null := json.RawMessage("null")
		result.Type, result.Metadata["cellView"] = "code", "form"
		result.ExecutionCount, result.Outputs = &null, &[]any{}
	}
	for line := range strings.Lines(strings.TrimSuffix(string(raw), "\n")) {
		filled, err := fill(line, texts, code)
		if err != nil {
			return cell{}, err
		}
		result.Source = append(result.Source, filled)
	}
	return result, nil
}

// fill replaces the placeholders of one line. In code a text becomes a string
// literal, except in a comment and inside of the quotes of a form field.
func fill(line string, texts map[string]string, code bool) (string, error) {
	comment := len(line)
	if code {
		comment = 0
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			comment = strings.Index(line, "# @param")
			if comment < 0 {
				comment = len(line)
			}
		}
	}
	var (
		out     strings.Builder
		problem error
		last    int
	)
	for _, at := range placeholder.FindAllStringSubmatchIndex(line, -1) {
		text, ok := texts[line[at[2]:at[3]]]
		switch {
		case !ok:
			problem = fmt.Errorf("there is no text %q", line[at[2]:at[3]])
		case code && at[0] < comment:
			text, problem = literal(text)
		case strings.Contains(text, "\n"):
			problem = fmt.Errorf("the text %q must fit on one line", line[at[2]:at[3]])
		}
		if problem != nil {
			return "", problem
		}
		out.WriteString(line[last:at[0]] + text)
		last = at[1]
	}
	return out.String() + line[last:], nil
}

// literal writes text as a Python string. JSON strings are valid Python.
func literal(text string) (string, error) { return jsonText(text) }

// jsonText writes value as JSON that people can read.
func jsonText(value any) (string, error) {
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(value)
	return strings.TrimSuffix(out.String(), "\n"), err
}
