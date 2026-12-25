package main

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// callPython defines the functions of the archive step and calls one of them for
// each of the arguments. The journeys run the whole step; here the functions meet
// far more input than they could.
func callPython(t *testing.T, function string, arguments, results any) {
	t.Helper()
	callPythonOf(t, "archive", function, arguments, results)
}

// callPythonOf is callPython for the step with this ID. An argument that is a list stands
// for several arguments.
func callPythonOf(t *testing.T, step, function string, arguments, results any) {
	t.Helper()
	const python = "python3"
	if err := exec.Command(python, "-I", "-c", "").Run(); err != nil { // Windows has a stand-in that only advertises it
		t.Skip("python3 is not installed")
	}
	source := strings.Join(cellSource(t, step), "")
	input, err := json.Marshal(map[string]any{"source": source, "function": function, "arguments": arguments})
	if err != nil {
		t.Fatal(err)
	}
	const script = `
import ast, base64, hashlib, json, re, sys
asked = json.loads(sys.stdin.buffer.read())
functions = [node for node in ast.parse(asked["source"]).body if isinstance(node, ast.FunctionDef)]
class Stop(Exception): pass
names = {"re": re, "json": json, "hashlib": hashlib, "Stop": Stop}
exec(compile(ast.Module(functions, []), "archive", "exec"), names)
def decoded(argument):
    return base64.b64decode(argument["bytes"]) if isinstance(argument, dict) else argument
def call(argument):
    try:
        if isinstance(argument, list):
            return names[asked["function"]](*map(decoded, argument))
        return names[asked["function"]](decoded(argument))
    except Stop as stop:
        return "Stop: " + str(stop)
json.dump([call(argument) for argument in asked["arguments"]], sys.stdout)
`
	cmd := exec.Command(python, "-I", "-c", script) // #nosec G204 -- fixed command
	var out, errOut bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), &out, &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("python3: %v\n%s", err, errOut.String())
	}
	if err := json.Unmarshal(out.Bytes(), results); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
}

func archiveCell(t *testing.T) []string {
	t.Helper()
	return cellSource(t, "archive")
}

func cellSource(t *testing.T, step string) []string {
	t.Helper()
	var book notebook
	if err := json.Unmarshal(mustNotebooks(t)["YT2Aorg.ipynb"], &book); err != nil {
		t.Fatal(err)
	}
	for _, cell := range book.Cells {
		if cell.ID == step {
			return cell.Source
		}
	}
	t.Fatalf("there is no step %s", step)
	return nil
}

// People paste what they have. Every link in it counts, and nothing else is
// taken for one.
func TestLinksInPastedText(t *testing.T) {
	const a, b = "https://www.youtube.com/watch?v=aaaaaaaaaa_", "https://www.youtube.com/watch?v=-bbbbbbbbb-"
	plain := func(link string) string { return strings.TrimPrefix(link, "https://www.") }
	type want struct {
		links  []string
		others string
	}
	tests := []struct {
		text string
		want want
	}{
		{"", want{nil, ""}},
		{a + " " + b, want{[]string{a, b}, ""}},
		{a + ", " + b + ",", want{[]string{a, b}, ""}},
		{a + "," + b + ";" + a, want{[]string{a, b}, ""}},
		{plain(a) + "," + plain(b), want{[]string{plain(a), plain(b)}, ""}},
		{a + b, want{[]string{a, b}, ""}},
		{"1. " + a + "\n2) " + b, want{[]string{a, b}, ""}},
		{"Kedvenc: " + a + " és " + b, want{[]string{a, b}, "Kedvenc: és"}},
		{"Kedvenc:" + a, want{[]string{a}, "Kedvenc:"}},
		{"(" + a + ") [" + b + "]. <" + b + ">", want{[]string{a, b}, ""}},
		{"„" + a + "” \"" + b + "\"", want{[]string{a, b}, ""}},
		{"*" + a + "* and `" + b + "`!", want{[]string{a, b}, "and"}},
		{"https:/www.youtube.com/watch?v=aaaaaaaaaa_ htps://www.youtube.com/watch?v=-bbbbbbbbb-", want{[]string{a, b}, ""}},
		{"HTTPS://www.youtube.com/watch?v=aaaaaaaaaa_ http://x.example/1", want{[]string{a, "http://x.example/1"}, ""}},
		{"www.twitch.tv/videos/12, youtu.be/aaaaaaaaaaa", want{[]string{"www.twitch.tv/videos/12", "youtu.be/aaaaaaaaaaa"}, ""}},
		{"https://en.wikipedia.org/wiki/A_(b) (https://x.example/a,b;c)", want{[]string{"https://en.wikipedia.org/wiki/A_(b)", "https://x.example/a,b;c"}, ""}},
		{"https://web.archive.org/web/2020/https://www.youtube.com/watch?v=aaaaaaaaaaa", want{[]string{"https://web.archive.org/web/2020/https://www.youtube.com/watch?v=aaaaaaaaaaa"}, ""}},
		{"https://x.example/?u=https://y.example/1", want{[]string{"https://x.example/?u=https://y.example/1"}, ""}},
		{"@journeys", want{[]string{"@journeys"}, ""}},
		{"@journeys @other", want{[]string{"@journeys", "@other"}, ""}},
		{"Hi @anna, look: " + a, want{[]string{a}, "Hi @anna, look:"}},
		{"anna@example.org", want{nil, "anna@example.org"}},
		{"macskavideo", want{nil, "macskavideo"}},
		{`C:\Users\Anna\lista.txt`, want{nil, `C:\Users\Anna\lista.txt`}},
		{"ftp://x.example/a.mp4 javascript:alert(1)", want{nil, "ftp://x.example/a.mp4 javascript:alert(1)"}},
		{"Title;Link\r\nFirst;" + a + "\r\nSecond;" + b + "\r\n", want{[]string{a, b}, "Title;Link First; Second;"}},
		{`{\field{\*\fldinst HYPERLINK "` + a + `"}}\par ` + b + `\par`, want{[]string{a, b}, `{\field{\*\fldinst HYPERLINK "}}\par \par`}},
	}
	var texts []string
	for _, tt := range tests {
		texts = append(texts, tt.text)
	}
	var results [][2][]string
	callPython(t, "find_links", texts, &results)
	for i, tt := range tests {
		links, others := results[i][0], strings.Join(results[i][1], " ")
		if !slices.Equal(links, tt.want.links) || others != tt.want.others {
			t.Errorf("%q\nlinks  %q, others %q\nwant   %q, others %q", tt.text, links, others, tt.want.links, tt.want.others)
		}
	}
}

// Notepad and Excel do not write what a program expects.
func TestFilesOfAnyEditorAreRead(t *testing.T) {
	const link = "https://youtu.be/aaaaaaaaaaa"
	wide := func(start []byte, text string) []byte {
		for _, letter := range []byte(text) {
			start = append(start, letter, 0)
		}
		return start
	}
	files := []map[string][]byte{
		{"bytes": []byte("\ufeff" + link)}, {"bytes": wide([]byte{0xff, 0xfe}, link)}, {"bytes": wide(nil, link)},
		{"bytes": append([]byte{0xe1, ' '}, link...)}, // one letter of an old code page
	}
	var texts []string
	callPython(t, "read_file", files, &texts)
	for i, text := range texts {
		if !strings.HasSuffix(text, link) || strings.Contains(text, "\ufeff") {
			t.Errorf("file %d is read as %q", i, text)
		}
	}
}

func TestCollectionNames(t *testing.T) {
	names := []string{" test_collection ", "https://archive.org/details/opensource_movies", "archive.org/details/my-own.1?tab=about#x", "Community Video", "https://x.example/", " "}
	var results []string
	callPython(t, "read_collection", names, &results)
	for i, want := range []string{"test_collection", "opensource_movies", "my-own.1", "Stop: \"Community Video\" is not the name", "Stop: \"https://x.example/\" is not", "Stop: The field collection is empty"} {
		if !strings.HasPrefix(results[i], want) {
			t.Errorf("%q gives %q, want %q", names[i], results[i], want)
		}
	}
}

// The step has to know its own form as it comes from GitHub: a field that differs
// from it was changed by the user.
func TestFreshFormIsTheForm(t *testing.T) {
	source := strings.Join(archiveCell(t), "")
	fresh := regexp.MustCompile(`(?m)^FRESH = \{(.*)\}$`).FindStringSubmatch(source)
	if fresh == nil {
		t.Fatal("there is no FRESH")
	}
	fields := strings.Split(fresh[1], ", ")
	if len(fields) != 6 {
		t.Errorf("fields = %q", fields)
	}
	for _, field := range fields {
		name, value, _ := strings.Cut(field, ": ")
		if line := "\n" + strings.Trim(name, `"`) + " = " + value + "  # @param"; !strings.Contains(source, line) {
			t.Errorf("the form does not have%s", line)
		}
	}
}

// Only the file with the right checksum counts. The others get a reason that helps.
func TestFilesThatAreNotTheProgram(t *testing.T) {
	good := smallProgram(elf.EM_X86_64, elf.PT_LOAD)
	sum := sha256.Sum256(good)
	wanted := hex.EncodeToString(sum[:])
	file := func(content []byte) any { return []any{map[string][]byte{"bytes": content}, wanted} }
	const wrong, damaged = "is not the program for Google Colab", "does not match the checksum"
	tests := []struct {
		name string
		file []byte
		want string
	}{
		{"the program", good, ""},
		{"nothing", []byte{}, wrong},
		{"a web page", []byte("<!DOCTYPE html>"), wrong},
		{"the program for ARM", smallProgram(elf.EM_AARCH64, elf.PT_LOAD), wrong},
		{"a part of it", good[:len(good)-1], damaged},
		{"another version", append(slices.Clone(good), 0), damaged},
	}
	var files []any
	for _, tt := range tests {
		files = append(files, file(tt.file))
	}
	var results []string
	callPythonOf(t, "install", "file_problem", files, &results)
	for i, tt := range tests {
		if (tt.want == "") != (results[i] == "") || !strings.Contains(results[i], tt.want) {
			t.Errorf("%s: %q, want %q", tt.name, results[i], tt.want)
		}
	}
}

// Nobody can enter a command in the notebook, so texts with one are not shown.
func TestTextsForTheTerminalAreRecognised(t *testing.T) {
	texts := map[string]bool{
		"run: yt2aorg jobs retry 7": true, "Run `yt2aorg check`.": true, "add --collection": true, "see `--limit`": true,
		"The yt2aorg/log.txt file": false, "Archived: a -- b": false, "https://x.example/--a": false, "YT2Aorg is ready": false,
	}
	names := slices.Sorted(maps.Keys(texts))
	var results []bool
	callPython(t, "for_terminal", names, &results)
	for i, name := range names {
		if results[i] != texts[name] {
			t.Errorf("%q: %t", name, results[i])
		}
	}
}

func TestShortAnswer(t *testing.T) {
	var results []string
	callPython(t, "short_answer", []string{"PUT x: refused: HTTP 503 SlowDown: (spam)", "no number"}, &results)
	if !slices.Equal(results, []string{"HTTP 503 SlowDown: (spam)", "no number"}) {
		t.Errorf("answers = %q", results)
	}
}
