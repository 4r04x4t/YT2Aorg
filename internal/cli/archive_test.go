package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// fakeRunner records calls and returns canned reports.
type fakeRunner struct {
	calls   []string
	opts    []app.Options
	reports map[string]app.Report
	err     error
	onEvent func(app.Event)
}

func (f *fakeRunner) ArchiveMany(_ context.Context, urls []string, opts app.Options) (app.Report, error) {
	f.opts = append(f.opts, opts)
	var rep app.Report
	for _, url := range urls {
		f.calls = append(f.calls, url)
		if f.onEvent != nil {
			f.onEvent(app.Event{Kind: app.EventDownloading, URL: url, Identifier: "youtube-x", Title: "A title"})
		}
		rep.Results = append(rep.Results, f.reports[url].Results...)
		rep.FromListing += f.reports[url].FromListing
	}
	if f.err != nil {
		return rep, f.err
	}
	return rep, nil
}

type harness struct {
	upload  bool
	lang    string
	runner  *fakeRunner
	gotCfg  config.Config
	paths   config.Paths
	stdout  bytes.Buffer
	stderr  bytes.Buffer
	factErr error
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	return &harness{
		lang:   "en",
		runner: &fakeRunner{reports: map[string]app.Report{}},
		paths:  config.Paths{Config: dir, Data: dir, Work: filepath.Join(dir, "work"), Bin: filepath.Join(dir, "bin")},
	}
}

func (h *harness) run(args ...string) int {
	deps := Deps{
		Lang:  h.lang,
		Paths: func() (config.Paths, error) { return h.paths, nil },
		NewRunner: func(_ context.Context, cfg config.Config, _ config.Paths, upload bool, onEvent func(app.Event)) (Runner, error) {
			h.gotCfg = cfg
			h.upload = upload
			h.runner.onEvent = onEvent
			if h.factErr != nil {
				return nil, h.factErr
			}
			return h.runner, nil
		},
	}
	return Execute(context.Background(), args, &h.stdout, &h.stderr, testInfo, deps)
}

const vURL = "https://www.youtube.com/watch?v=aaaaaaaaaaa"

func TestArchiveCommandDone(t *testing.T) {
	h := newHarness(t)
	h.runner.reports[vURL] = app.Report{Results: []app.Result{{URL: vURL, Identifier: "youtube-aaaaaaaaaaa", Title: "T", Status: app.StatusDone, ItemURL: "https://archive.org/details/youtube-aaaaaaaaaaa"}}}
	if code := h.run("archive", vURL); code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, h.stderr.String())
	}
	out := h.stdout.String()
	for _, want := range []string{"downloading", "done", "https://archive.org/details/youtube-aaaaaaaaaaa", "1 done"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
}

func TestArchiveCommandFlagsOverrideConfig(t *testing.T) {
	h := newHarness(t)
	if err := os.WriteFile(h.paths.ConfigFile(), []byte("collection: from_config\nproxy: http://cfg:1\nstreams: separate\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cookies := filepath.Join(t.TempDir(), "c.txt")
	if err := os.WriteFile(cookies, []byte("# Netscape HTTP Cookie File\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code := h.run("archive", "--collection", "from_flag", "--cookies", cookies, "--dry-run", "--include-members-only",
		"--fill-incomplete", "--meta", "subject=one", "--meta", "language=eng", vURL)
	if code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, h.stderr.String())
	}
	o := h.runner.opts[0]
	if h.upload {
		t.Error("dry run must not require upload")
	}
	if o.Collection != "from_flag" || !o.DryRun || !o.FillIncomplete || o.Fetch.CookiesFile != cookies ||
		o.Fetch.Proxy != "http://cfg:1" || o.Fetch.Streams != domain.StreamsSeparate {
		t.Errorf("opts = %+v", o)
	}
	if got := h.gotCfg.Collection; got != "from_flag" {
		t.Errorf("config collection = %q", got)
	}
	if m := o.Meta; len(m["subject"]) != 1 || m["language"][0] != "eng" {
		t.Errorf("meta = %v", m)
	}
}

func TestArchiveCommandBatchFileSequential(t *testing.T) {
	h := newHarness(t)
	list := filepath.Join(t.TempDir(), "list.txt")
	content := "# my list\nhttps://www.youtube.com/watch?v=bbbbbbbbbbb\n\n  https://www.youtube.com/watch?v=ccccccccccc  \n"
	if err := os.WriteFile(list, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.run("archive", "--batch-file", list, "--collection", "c", vURL); code != 0 {
		t.Fatalf("code = %d stderr = %s", code, h.stderr.String())
	}
	want := vURL + ",https://www.youtube.com/watch?v=bbbbbbbbbbb,https://www.youtube.com/watch?v=ccccccccccc"
	if got := strings.Join(h.runner.calls, ","); got != want {
		t.Errorf("calls = %s", got)
	}
}

func TestArchiveCommandBulkNeedsCollection(t *testing.T) {
	h := newHarness(t)
	if code := h.run("archive", vURL, "https://www.youtube.com/watch?v=bbbbbbbbbbb"); code != 1 {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(h.stderr.String(), "--collection") {
		t.Errorf("stderr = %s", h.stderr.String())
	}
}

// Who is told to name a collection must also be told which ones there are.
// archive.org creates an own collection only for users with 50 items, so the
// first videos of everybody go to a public one.
func TestCollectionAdviceNamesWhatToUse(t *testing.T) {
	const second = "https://www.youtube.com/watch?v=bbbbbbbbbbb"
	advice := map[string][]string{
		"en": {"--collection", "opensource_movies", "test_collection", "30 days", "50 items"},
		"hu": {"--collection", "opensource_movies", "test_collection", "30 nap", "50 elem"},
	}
	for lang, want := range advice {
		check := func(what, text string) {
			t.Helper()
			for _, part := range want {
				if !strings.Contains(text, part) {
					t.Errorf("%s, %s: %q is missing in:\n%s", lang, what, part, text)
				}
			}
			for _, wrong := range []string{"not allowed", "abuse", "{"} {
				if strings.Contains(text, wrong) {
					t.Errorf("%s, %s contains %q:\n%s", lang, what, wrong, text)
				}
			}
		}

		h := newHarness(t)
		h.lang = lang
		if code := h.run("archive", vURL, second); code != ExitError || len(h.runner.calls) != 0 {
			t.Errorf("two links: code = %d, calls = %v", code, h.runner.calls)
		}
		check("two links", h.stderr.String())

		h = newHarness(t)
		h.lang, h.runner.err = lang, app.ErrCollectionRequired
		h.run("archive", "https://www.youtube.com/@example/videos")
		check("a channel", h.stderr.String())

		code, _, errOut := runWith(t, jobsDeps(lang, &fakeJobService{addErr: fmt.Errorf("add: %w", app.ErrCollectionRequired)}), "jobs", "add", vURL, second)
		if code != ExitError {
			t.Errorf("jobs add: code = %d", code)
		}
		check("jobs add", errOut)

		code, _, errOut = runWith(t, Deps{Lang: lang}, "channels", "add", "https://www.youtube.com/@example")
		if code != ExitError {
			t.Errorf("channels add: code = %d", code)
		}
		check("channels add", errOut)
	}
}

func TestDryRunWithoutACollectionSaysThatOneIsNeeded(t *testing.T) {
	const second = "https://www.youtube.com/watch?v=bbbbbbbbbbb"
	planned := func(urls ...string) app.Report {
		var rep app.Report
		for _, url := range urls {
			rep.Results = append(rep.Results, app.Result{URL: url, Identifier: "youtube-x", Status: app.StatusPlanned})
		}
		return rep
	}
	channel := "https://www.youtube.com/@example/videos"
	for _, tt := range []struct {
		name   string
		args   []string
		advice bool
	}{
		{"two links", []string{vURL, second}, true},
		{"a channel", []string{channel}, true},
		{"one video", []string{vURL}, false},
		{"two links and a collection", []string{"--collection", "test_collection", vURL, second}, false},
	} {
		h := newHarness(t)
		h.runner.reports = map[string]app.Report{vURL: planned(vURL), second: planned(second), channel: planned(vURL, second)}
		if code := h.run(append([]string{"archive", "--dry-run"}, tt.args...)...); code != ExitOK {
			t.Errorf("%s: code = %d, stderr = %s", tt.name, code, h.stderr.String())
		}
		out := h.stdout.String()
		if got := strings.Contains(out, "opensource_movies") && strings.Contains(out, "only a plan"); got != tt.advice {
			t.Errorf("%s: advice = %t, want %t:\n%s", tt.name, got, tt.advice, out)
		}
	}
}

func TestArchiveCommandExitCodes(t *testing.T) {
	tests := []struct {
		name    string
		status  app.Status
		err     error
		runErr  error
		factErr error
		args    []string
		want    int
		wantOut string
	}{
		{name: "skipped is success", status: app.StatusSkipped, err: domain.ErrAlreadyArchived, want: 0, wantOut: "already archived"},
		{name: "failed", status: app.StatusFailed, err: errors.New("upload: boom"), want: 3, wantOut: "upload: boom"},
		{name: "blocked", status: app.StatusBlocked, err: domain.ErrBotCheck, want: 3, wantOut: "cookies"},
		{name: "age restricted hint", status: app.StatusBlocked, err: domain.ErrAgeRestricted, want: 3, wantOut: "--cookies"},
		{name: "cancelled run is fatal", runErr: context.Canceled, want: 1},
		{name: "collection required", runErr: app.ErrCollectionRequired, want: 1, wantOut: "--collection"},
		{name: "missing cookies file", args: []string{"archive", "--cookies", "/nonexistent/cookies.txt", vURL}, want: 1, wantOut: "cookies file"},
		{name: "bad sections", args: []string{"archive", "--sections", "nope", vURL}, want: 1, wantOut: "--sections"},
		{name: "bad link", args: []string{"archive", "javascript:alert(1)"}, want: 1},
		{name: "incomplete item hint", status: app.StatusBlocked, err: domain.ErrIncompleteItem, want: 3, wantOut: "--fill-incomplete"},
		{name: "busy archive hint", status: app.StatusFailed, err: fmt.Errorf("upload: %w", domain.ErrArchiveBusy), want: 3,
			wantOut: "run the command again later"},
		{name: "factory error", factErr: errors.New("yt-dlp not found"), want: 1},
		{name: "no urls", args: []string{"archive"}, want: 1},
		{name: "bad meta", args: []string{"archive", "--meta", "novalue", vURL}, want: 1},
		{name: "bad streams", args: []string{"archive", "--streams", "transcode", vURL}, want: 1},
		{name: "missing batch file", args: []string{"archive", "--batch-file", "/nonexistent/list.txt"}, want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.runner.err = tt.runErr
			h.factErr = tt.factErr
			if tt.status != "" {
				h.runner.reports[vURL] = app.Report{Results: []app.Result{{URL: vURL, Status: tt.status, Err: tt.err, Identifier: "youtube-aaaaaaaaaaa"}}}
			}
			args := tt.args
			if args == nil {
				args = []string{"archive", vURL}
			}
			if code := h.run(args...); code != tt.want {
				t.Fatalf("code = %d, want %d (stderr %s)", code, tt.want, h.stderr.String())
			}
			if all := h.stdout.String() + h.stderr.String(); !strings.Contains(all, tt.wantOut) {
				t.Errorf("output missing %q:\n%s", tt.wantOut, all)
			}
		})
	}
}

// A channel need not have a Shorts or a Live tab. A tab that is not there is no
// skipped video, so the totals must match the videos.
func TestArchiveCommandDoesNotCountMissingSections(t *testing.T) {
	h := newHarness(t)
	h.runner.reports[vURL] = app.Report{Results: []app.Result{
		{URL: vURL, Status: app.StatusSkipped, Err: domain.ErrAlreadyArchived, Identifier: "youtube-aaaaaaaaaaa"},
		{URL: vURL + "/shorts", Status: app.StatusSkipped, Err: domain.ErrSectionMissing},
	}}
	if code := h.run("archive", vURL); code != 0 {
		t.Fatalf("code = %d", code)
	}
	if out := h.stdout.String(); !strings.Contains(out, "1 skipped") || !strings.Contains(out, "no such section") {
		t.Errorf("output:\n%s", out)
	}
}

func TestArchiveCommandDryRunPrintsMetadata(t *testing.T) {
	h := newHarness(t)
	md := domain.Metadata{}
	md.Set("title", "Me at the zoo")
	md.Set("collection", "opensource_movies")
	h.runner.reports[vURL] = app.Report{Results: []app.Result{{URL: vURL, Status: app.StatusPlanned, Identifier: "youtube-jNQXAC9IVRw", Metadata: md}}}
	if code := h.run("archive", "--dry-run", vURL); code != 0 {
		t.Fatalf("code = %d", code)
	}
	out := h.stdout.String()
	if !strings.Contains(out, "youtube-jNQXAC9IVRw") || !strings.Contains(out, "collection: opensource_movies") || strings.Index(out, "collection:") > strings.Index(out, "title:") {
		t.Errorf("dry-run output (want sorted keys):\n%s", out)
	}
}

func TestArchiveCommandBadConfig(t *testing.T) {
	h := newHarness(t)
	if err := os.WriteFile(h.paths.ConfigFile(), []byte("colection: typo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.run("archive", vURL); code != 1 {
		t.Fatalf("code = %d", code)
	}
}

func TestArchiveCommandExplicitConfigFlag(t *testing.T) {
	h := newHarness(t)
	cfgPath := filepath.Join(t.TempDir(), "other.yaml")
	if err := os.WriteFile(cfgPath, []byte("collection: other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.run("archive", "--config", cfgPath, vURL); code != 0 {
		t.Fatalf("code = %d", code)
	}
	if h.runner.opts[0].Collection != "other" {
		t.Errorf("collection = %q", h.runner.opts[0].Collection)
	}
}

func TestArchiveCommandPathsError(t *testing.T) {
	var out, errOut bytes.Buffer
	deps := Deps{Paths: func() (config.Paths, error) { return config.Paths{}, errors.New("no home") }}
	if code := Execute(context.Background(), []string{"archive", vURL}, &out, &errOut, testInfo, deps); code != 1 {
		t.Fatalf("code = %d", code)
	}
}

func TestArchiveCommandHungarian(t *testing.T) {
	h := newHarness(t)
	h.lang = "hu"
	h.runner.reports[vURL] = app.Report{Results: []app.Result{{URL: vURL, Identifier: "youtube-aaaaaaaaaaa", Status: app.StatusSkipped, Err: domain.ErrAlreadyArchived}}}
	if code := h.run("archive", vURL); code != 0 {
		t.Fatalf("code = %d", code)
	}
	out := h.stdout.String()
	for _, want := range []string{"letöltés", "kihagyva", "már archiválva", "0 kész"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestLangFlagWins(t *testing.T) {
	h := newHarness(t)
	h.runner.reports[vURL] = app.Report{Results: []app.Result{{URL: vURL, Status: app.StatusDone}}}
	if code := h.run("--lang", "hu", "archive", vURL); code != 0 {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(h.stdout.String(), "1 kész") {
		t.Errorf("out = %s", h.stdout.String())
	}
}

func TestDetectLanguage(t *testing.T) {
	t.Setenv("YT2AORG_LANG", "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "hu_HU.UTF-8")
	if got := detectLanguage("", ""); got != "hu" {
		t.Errorf("from LANG = %q", got)
	}
	if got := detectLanguage("en", "hu"); got != "en" {
		t.Errorf("flag should win: %q", got)
	}
	t.Setenv("LANG", "C")
	if got := detectLanguage("", ""); got != "en" {
		t.Errorf("C locale = %q", got)
	}
	t.Setenv("LANG", "")
	if got := detectLanguage("", ""); got != "en" {
		t.Errorf("empty = %q", got)
	}
}

func TestArchiveCommandExpandsLinks(t *testing.T) {
	h := newHarness(t)
	if code := h.run("archive", "--collection", "c", "--sections", "videos,streams", "@example",
		"https://www.youtube.com/watch?v=jNQXAC9IVRw&list=PLx"); code != 0 {
		t.Fatalf("code = %d %s", code, h.stderr.String())
	}
	want := "https://www.youtube.com/@example/videos https://www.youtube.com/@example/streams https://www.youtube.com/watch?v=jNQXAC9IVRw"
	if got := strings.Join(h.runner.calls, " "); got != want {
		t.Errorf("calls = %s", got)
	}
	if !h.upload {
		t.Error("a real run must require upload")
	}
}

func TestSanitize(t *testing.T) {
	for text, want := range map[string]string{ // #nosec G101 -- a terminal sequence, not a password
		"ok\x1b]0;pwned\x07\r\nline\u009b2J": "ok]0;pwned line2J",
		"one line":                           "one line",
		"  indented  ":                       "  indented  ",
		"ERROR: first\n\n  second\tthird\n":  "ERROR: first second third",
	} {
		if got := sanitize(text); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", text, got, want)
		}
	}
}

// An error of yt-dlp can have several lines. Without a space between them the
// last word of one runs into the first of the next.
func TestArchiveCommandKeepsTheWordsOfALongError(t *testing.T) {
	h := newHarness(t)
	err := errors.New("download: fragment 3 not found\nunable to continue\n\tgiving up")
	h.runner.reports[vURL] = app.Report{Results: []app.Result{{URL: vURL, Status: app.StatusFailed, Err: err}}}
	h.run("archive", vURL)
	if want := "(download: fragment 3 not found unable to continue giving up)"; !strings.Contains(h.stdout.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, h.stdout.String())
	}
}

func TestArchiveCommandSanitizesTitles(t *testing.T) {
	h := newHarness(t)
	md := domain.Metadata{}
	md.Set("title", "evil\x1b[2Jtitle")
	h.runner.reports[vURL] = app.Report{Results: []app.Result{{URL: vURL, Identifier: "youtube-x\x1b[31m", Status: app.StatusPlanned, Metadata: md}}}
	if code := h.run("archive", "--dry-run", vURL); code != 0 {
		t.Fatalf("code = %d", code)
	}
	if strings.ContainsRune(h.stdout.String(), 0x1b) {
		t.Errorf("escape sequence reached the terminal: %q", h.stdout.String())
	}
}

// Every reason a user can act on is told in the user's language.
func TestArchiveCommandExplainsProblems(t *testing.T) {
	for _, tt := range []struct {
		err    error
		en, hu string
	}{
		{fmt.Errorf("upload: %w", domain.ErrArchiveKeys), "rejected the access keys; correct them with yt2aorg setup", "javítsa őket a yt2aorg setup"},
		{domain.ErrArchiveAccess, "may not upload to this collection", "nem tölthet fel ebbe a gyűjteménybe"},
		{domain.ErrIdentifierTaken, "another video already uses this item name", "egy másik videó már használja"},
		{domain.ErrItemUncertain, "may hold this video or another one", "ez a videó vagy egy másik"},
		{domain.ErrRemoteFileDiffers, "nothing was overwritten", "semmi sem lett felülírva"},
		{app.ErrItemPending, "try again later", "próbálja újra később"},
		{domain.ErrCookiesFile, "export the file again", "exportálja újra"},
		{domain.ErrPrivateLink, "would become public", "nyilvánossá válna"},
		{domain.ErrAccessUnverified, "without signing in", "bejelentkezés nélkül"},
		{domain.ErrAgeRestricted, "retry with --cookies", "--cookies kapcsolóval"},
		{domain.ErrSectionMissing, "(the channel has no such section)", "(a csatornának nincs ilyen szekciója)"},
		{app.ErrNoVideos, "(no video found at this link)", "(ezen a hivatkozáson nem található videó)"},
		{app.ErrListedElsewhere, "(already listed by an earlier link)", "(egy korábbi hivatkozás már tartalmazza)"},
	} {
		for lang, want := range map[string]string{"en": tt.en, "hu": tt.hu} {
			h := newHarness(t)
			h.lang = lang
			h.runner.reports[vURL] = app.Report{Results: []app.Result{{URL: vURL, Status: app.StatusBlocked, Err: tt.err}}}
			if code := h.run("archive", vURL); code != ExitIncomplete || !strings.Contains(h.stdout.String(), want) {
				t.Errorf("%s: %v: code = %d, output lacks %q:\n%s", lang, tt.err, code, want, h.stdout.String())
			}
		}
	}
}

func TestUnusableCookiesFileIsExplained(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "typo.txt")
	for lang, want := range map[string]string{
		"en": "The cookies file " + missing + " cannot be used", "hu": missing + " sütifájl nem használható",
	} {
		h := newHarness(t)
		h.lang = lang
		if code := h.run("archive", "--cookies", missing, vURL); code != ExitError ||
			!strings.Contains(h.stderr.String(), want) || strings.Count(h.stderr.String(), missing) != 1 {
			t.Errorf("%s: code = %d, stderr = %q; want %q", lang, code, h.stderr.String(), want)
		}
	}
}
