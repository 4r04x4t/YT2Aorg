package cli

import (
	"bytes"
	"context"
	"errors"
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
	if o.Collection != "from_flag" || !o.DryRun || !o.IncludeMembersOnly || !o.FillIncomplete || o.Fetch.CookiesFile != cookies ||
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

func TestArchiveCommandEnablesFileResume(t *testing.T) {
	h := newHarness(t)
	h.runner.reports[vURL] = app.Report{Results: []app.Result{{
		URL: vURL, Status: app.StatusDone,
	}}}
	if code := h.run("archive", "--fill-incomplete", "--resume-files", vURL); code != ExitOK {
		t.Fatalf("code=%d stderr=%s", code, h.stderr.String())
	}
	if len(h.runner.opts) != 1 || !h.runner.opts[0].ResumeFiles ||
		!h.runner.opts[0].FillIncomplete {
		t.Fatalf("options = %+v", h.runner.opts)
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
	if got := sanitize("ok\x1b]0;pwned\x07\r\nline\u009b2J"); got != "ok]0;pwnedline2J" {
		t.Errorf("sanitize = %q", got)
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
