package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/stops"
)

// Every name that the program can report has its words in the notebook.
func TestEveryReasonHasWordsInTheNotebook(t *testing.T) {
	for _, kind := range otherKinds() {
		if app.ProblemKey(kind) == kind {
			t.Errorf("%s is among the problem keys, so it needs no place here", kind)
		}
	}
	for _, language := range []string{"en", "hu"} {
		raw, err := stopTexts(language)
		if err != nil {
			t.Fatal(err)
		}
		var texts map[string]string
		if err := json.Unmarshal([]byte(raw), &texts); err != nil {
			t.Fatal(err)
		}
		for _, kind := range append(app.ProblemKeys(), otherKinds()...) {
			if missing := texts[kind] == ""; missing != slices.Contains(stops.NotInNotebook(), kind) {
				t.Errorf("%s: %s has the words %q", language, kind, texts[kind])
			}
		}
	}
}

// runCell defines the functions and texts of the archive step in a folder of its own, and
// runs script with them.
func runCell(t *testing.T, language, script string) string {
	t.Helper()
	const python = "python3"
	if err := exec.Command(python, "-I", "-c", "").Run(); err != nil { // Windows has a stand-in that only advertises it
		t.Skip("python3 is not installed")
	}
	var book notebook
	if err := json.Unmarshal(mustNotebooks(t)[fileName(language)], &book); err != nil {
		t.Fatal(err)
	}
	source := ""
	for _, cell := range book.Cells {
		if cell.ID == "archive" {
			source = strings.Join(cell.Source, "")
		}
	}
	const prepare = `
import ast, json, pathlib, sys, time
HOME = pathlib.Path(sys.argv[1])
REPORT, LOG, PLANNED = (HOME / name for name in ("report.txt", "log.txt", "planned.json"))
LOG.write_text(time.strftime("%Y-%m-%d %H:%M:%S") + "  begin\n")
unproven, completed = {}, set()
wanted = ("STOPS", "NEVER", "ENDS")
body = [node for node in ast.parse(sys.stdin.read()).body if isinstance(node, ast.FunctionDef)
        or isinstance(node, ast.Assign) and getattr(node.targets[0], "id", "") in wanted]
exec(compile(ast.Module(body, []), "archive", "exec"), globals())
save_to_drive = lambda: None
`
	cmd := exec.Command(python, "-I", "-c", prepare+script, t.TempDir()) // #nosec G204 -- fixed command
	var out, errOut bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(source), &out, &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("python3: %v\n%s", err, errOut.String())
	}
	return out.String()
}

// The screen and report.txt say for every reason and every outcome what helps and when it
// goes on, and the end of a run does so as well.
func TestTheNotebookExplainsEveryStop(t *testing.T) {
	const script = `
for kind in STOPS:
    if "." in kind:
        continue
    for status in ("later", "blocked", "failed", "skipped"):
        news = {"type": "result", "status": status, "reason": kind, "title": "T", "text": "Not archived: T (why)", "cause": "Why.", "url": "u"}
        lines = explain(news)
        assert len(lines) >= 3 and STOPS[kind] in lines and lines[-1].strip(), (kind, status, lines)
        note(news)
        entry = REPORT.read_text(encoding="utf-8").splitlines()[-1].split("\t")
        assert len(entry) == 4 and entry[1] == status and lines[-1] in entry[3], entry
    for end in ("waits", "held", "refused"):
        text = why_ended({"status": end, "reason": kind, "wait_seconds": 7200, "cause": "Why.", "text": "run yt2aorg jobs retry"})
        assert len(text) > 40 and "yt2aorg jobs" not in text and "{" not in text, (kind, end, text)
command = {"type": "result", "status": "blocked", "reason": "archive_spam", "title": "T", "text": "T; run: yt2aorg jobs retry J", "cause": "Why.", "detail": "ANSWER"}
assert "yt2aorg jobs" not in " ".join(explain(command)) and "ANSWER" in " ".join(explain(command))
begin_report()
begin_report()
print(REPORT.read_text(encoding="utf-8"))
print(why_ended({"status": "waits", "reason": "bot_check", "wait_seconds": 7200, "text": "x"}))
`
	for language, want := range map[string][]string{
		"en": {"The last session was cut off at", "Google ends a session", "your own server or a computer at home", "2 hours 0 minutes"},
		"hu": {"A legutóbbi munkamenet ekkor megszakadt", "A Google legfeljebb 12 óra", "otthoni számítógépről", "2 óra 0 perc"},
	} {
		out := runCell(t, language, script)
		for _, text := range want {
			if !strings.Contains(out, text) {
				t.Errorf("%s: the output lacks %q:\n%s", language, text, out[max(0, len(out)-1500):])
			}
		}
	}
}

// A program that dies without a last word is a stop as well, and one end names one time.
func TestTheNotebookExplainsASilentEnd(t *testing.T) {
	const script = `
silent = [node.value for node in ast.walk(ast.Module(body, [])) if isinstance(node, ast.Constant) and "{code}" in str(node.value)]
print(silent[0].format(code=3))
print(why_ended({"status": "waits", "reason": "site_unreachable", "wait_seconds": 7200, "cause": "Why.", "text": "x"}))
collection = {"status": "refused", "cause": "Why.", "text": "x"}
assert why_ended(collection) == why_ended({**collection, "reason": "archive_access"}), why_ended({**collection, "reason": "archive_access"})
`
	for language, want := range map[string][]string{
		"en": {"code 3", "log.txt", "It does not go on by itself: run this step again.", "report it", "The earliest time to run this step again is in 2 hours 0 minutes."},
		"hu": {"3 kóddal", "log.txt", "Magától nem folytatódik: futtassa újra ezt a lépést.", "jelentse", "Ezt a lépést legkorábban ennyi idő múlva futtassa újra: 2 óra 0 perc."},
	} {
		out := runCell(t, language, script)
		for _, text := range want {
			if !strings.Contains(out, text) {
				t.Errorf("%s: the output lacks %q:\n%s", language, text, out)
			}
		}
	}
}
