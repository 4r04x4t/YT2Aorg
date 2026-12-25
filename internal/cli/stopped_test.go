package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

// interruptedRunner is a run during which the user presses Ctrl+C.
type interruptedRunner struct {
	stop   context.CancelFunc
	report app.Report
	err    error
}

func (r interruptedRunner) ArchiveMany(ctx context.Context, _ []string, _ app.Options) (app.Report, error) {
	r.stop()
	if r.err != nil {
		return r.report, r.err
	}
	return r.report, ctx.Err()
}

func runInterrupted(t *testing.T, lang string, runner interruptedRunner, args ...string) (code int, out, errOut string) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	runner.stop = stop
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	code = Execute(ctx, append([]string{"archive"}, args...), &stdout, &stderr, testInfo, Deps{
		Lang:  lang,
		Paths: func() (config.Paths, error) { return config.Paths{Config: dir, Data: dir, Work: dir, Bin: dir}, nil },
		NewRunner: func(context.Context, config.Config, config.Paths, bool, func(app.Event)) (Runner, error) {
			return runner, nil
		},
	})
	return code, stdout.String(), stderr.String()
}

// After Ctrl+C the user has to know what is on archive.org and how to go on. An
// internal text such as "context canceled" says neither.
func TestStoppedArchiveSaysWhatTheItemHolds(t *testing.T) {
	t.Parallel()

	const page = "https://archive.org/details/youtube-x"
	files := []string{"x.info.json", "x.f137.mp4", "x.f140.m4a"}
	for name, tt := range map[string]struct {
		confirmed int // -1: the upload has not begun
		en, hu    []string
		fill      bool
	}{
		"before the upload":   {-1, []string{"nothing was uploaded"}, []string{"semmi sem került fel"}, false},
		"before the video":    {1, []string{"does not hold the video yet", page}, []string{"a videó még nincs benne", page}, true},
		"between two streams": {2, []string{"holds x.info.json, x.f137.mp4, but not x.f140.m4a", page, "add"}, []string{"x.f140.m4a", page}, false},
		"after the last file": {3, []string{"everything was uploaded", page}, []string{"minden felkerült", page}, false},
	} {
		for lang, want := range map[string][]string{"en": tt.en, "hu": tt.hu} {
			result := app.Result{URL: vURL, Identifier: "youtube-x", Status: app.StatusFailed,
				Err: fmt.Errorf("upload: %w", context.Canceled)}
			if tt.confirmed >= 0 {
				result.Upload = app.NewUploadProgress(files, tt.confirmed)
			}
			done := app.Result{URL: vURL, Identifier: "youtube-first", Status: app.StatusDone, ItemURL: "https://archive.org/details/youtube-first"}
			code, out, errOut := runInterrupted(t, lang, interruptedRunner{report: app.Report{Results: []app.Result{done, result}}}, vURL)
			if code != ExitError {
				t.Errorf("%s: code = %d", name, code)
			}
			for _, part := range append(want, "youtube-first") {
				if !strings.Contains(out, part) {
					t.Errorf("%s, %s: output lacks %q:\n%s", name, lang, part, out)
				}
			}
			if strings.Contains(out+errOut, "context canceled") || strings.Contains(out+errOut, "{") {
				t.Errorf("%s, %s: internal text:\n%s%s", name, lang, out, errOut)
			}
			if got := strings.Contains(out, "--fill-incomplete"); got != tt.fill {
				t.Errorf("%s, %s: advises --fill-incomplete = %t, want %t:\n%s", name, lang, got, tt.fill, out)
			}
			if stopped := map[string]string{"en": "Stopped.\n", "hu": "Leállítva.\n"}[lang]; errOut != stopped {
				t.Errorf("%s, %s: stderr = %q, want %q", name, lang, errOut, stopped)
			}
			if summary := map[string]string{"en": "1 done, 0 planned, 0 skipped, 0 blocked, 0 failed", "hu": "1 kész"}[lang]; !strings.Contains(out, summary) {
				t.Errorf("%s, %s: the stopped video is counted:\n%s", name, lang, out)
			}
		}
	}
}

// A video that failed before Ctrl+C keeps its reason, and an error that comes
// from the interruption is not shown as one.
func TestStoppedArchiveKeepsEarlierFailures(t *testing.T) {
	t.Parallel()

	failed := app.Result{URL: vURL, Identifier: "youtube-x", Status: app.StatusFailed, Err: errors.New("upload: disk on fire")}
	_, out, errOut := runInterrupted(t, "en", interruptedRunner{report: app.Report{Results: []app.Result{failed}}, err: errors.New("signal: interrupt")}, vURL)
	if !strings.Contains(out, "disk on fire") || !strings.Contains(out, "1 failed") || errOut != "Stopped.\n" {
		t.Errorf("output:\n%s\nstderr: %q", out, errOut)
	}
	if !strings.Contains(out, "run the same command again") {
		t.Errorf("no word about the rest of the list:\n%s", out)
	}
}

// waitingPrompt never gets an answer.
type waitingPrompt struct{ stop context.CancelFunc }

func (p waitingPrompt) Line(ctx context.Context, _ string) (string, error) {
	p.stop()
	<-ctx.Done()
	return "", ctx.Err()
}

func (p waitingPrompt) Secret(ctx context.Context, question string) (string, error) {
	return p.Line(ctx, question)
}

func TestStoppedSetup(t *testing.T) {
	t.Parallel()

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	setup := &fakeSetup{}
	var stdout, stderr bytes.Buffer
	code := Execute(ctx, []string{"setup", "--skip-tools"}, &stdout, &stderr, testInfo, Deps{
		Lang: "en", Setup: setup, Prompt: waitingPrompt{stop}, Checker: fakeChecker{},
		Paths: func() (config.Paths, error) { return config.Paths{}, nil },
	})
	if code != ExitError || stderr.String() != "Stopped.\n" || setup.savedKeys != [2]string{} {
		t.Errorf("code = %d, stderr = %q, keys = %v", code, stderr.String(), setup.savedKeys)
	}
}
