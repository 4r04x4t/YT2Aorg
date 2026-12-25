package cli

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type fakeCare struct {
	overview ServerOverview
	taken    TakenOver
	err      error
	created  bool
	hasBot   bool
	saveErr  error

	got     string
	problem error
	token   string
	admin   int64
}

func (c *fakeCare) Overview(context.Context, config.Config, config.Paths) (ServerOverview, error) {
	return c.overview, c.err
}

func (c *fakeCare) Backup(_ context.Context, _ config.Config, _ config.Paths, out io.Writer) (ServerBackup, error) {
	if c.err != nil {
		return ServerBackup{}, c.err
	}
	_, err := io.WriteString(out, "the copy")
	return ServerBackup{Format: 15, SHA256: "abc"}, err
}

func (c *fakeCare) PutBack(_ context.Context, _ config.Config, _ config.Paths, in io.Reader) error {
	return errors.Join(c.err, c.read(in))
}

func (c *fakeCare) read(in io.Reader) error {
	if in == nil {
		c.got = "nothing"
		return nil
	}
	content, err := io.ReadAll(in)
	c.got = string(content)
	return err
}

func (c *fakeCare) TakeOver(_ context.Context, _ config.Config, _ config.Paths, source string, _ io.Reader) (TakenOver, error) {
	c.got = source
	return c.taken, c.err
}

func (c *fakeCare) Support(_ context.Context, _ config.Config, problem error, _ config.Paths, in io.Reader, out io.Writer) error {
	c.problem = problem
	_, err := io.WriteString(out, "the bundle")
	return errors.Join(c.err, err, c.read(in))
}

func (c *fakeCare) Prepare(config.Paths) (bool, error)      { return c.created, c.err }
func (c *fakeCare) HasBot(config.Config, config.Paths) bool { return c.hasBot }
func (c *fakeCare) SaveBot(_ config.Config, _ config.Paths, token string, admin int64) error {
	c.token, c.admin = token, admin
	return c.saveErr
}

func TestServerStatusTellsWhetherAStopCutsSomethingOff(t *testing.T) {
	idle := ServerOverview{QueueOverview: domain.QueueOverview{Format: 15, Downloading: 1}}
	code, out, _ := runWith(t, Deps{Care: &fakeCare{overview: idle}}, "server", "status")
	if code != ExitOK || !strings.Contains(out, "downloads: 1") || strings.Contains(out, "cut off") {
		t.Errorf("idle: code=%d\n%s", code, out)
	}
	busy := ServerOverview{
		QueueOverview: domain.QueueOverview{
			Format: 15, Recording: 1, CutOff: 2, Refused: 3, Held: true, Channels: 4, Jobs: map[domain.JobState]int64{domain.JobQueued: 5},
			Unsent: domain.UnsentTotal{Streams: 1, Segments: 6, Bytes: 7_000_000_000, Length: 90 * time.Minute},
		},
		Downloads: FolderTotal{Count: 8, Bytes: 1}, Private: FolderTotal{Count: 9, Bytes: 1},
	}
	for lang, wants := range map[string][]string{
		"en": {"recordings of streams: 1", "cut off an upload or a recording", "not finished: 2", "NOT on archive.org", "1h30m0s", "not uploaded yet: 8",
			"private folder: 9", "5 in the queue", "refused: 3", "on hold", "Watched channels: 4"},
		"hu": {"adás felvétele: 1", "NINCS az archive.orgon", "Figyelt csatornák: 4"},
	} {
		code, out, _ = runWith(t, Deps{Lang: lang, Care: &fakeCare{overview: busy}}, "server", "status")
		if code != ExitIncomplete {
			t.Errorf("busy: code=%d", code)
		}
		for _, want := range wants {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in\n%s", want, out)
			}
		}
	}
	if code, out, _ := runWith(t, Deps{Care: &fakeCare{err: fs.ErrNotExist}}, "server", "status"); code != ExitOK || !strings.Contains(out, "no job list yet") {
		t.Errorf("no queue: code=%d\n%s", code, out)
	}
	if code, _, _ := runWith(t, Deps{Care: &fakeCare{err: errors.New("broken")}}, "server", "status"); code != ExitError {
		t.Errorf("broken: code=%d", code)
	}
	if code, _, _ := runWith(t, Deps{}, "server", "status"); code != ExitError {
		t.Errorf("not wired: code=%d", code)
	}
}

func TestServerSupportLeavesNoFileAfterAnError(t *testing.T) {
	dir := t.TempDir()
	good, bad, parts := filepath.Join(dir, "good.tar.gz"), filepath.Join(dir, "bad.tar.gz"), filepath.Join(dir, "parts.tar")
	if err := os.WriteFile(parts, []byte("collected"), 0o600); err != nil {
		t.Fatal(err)
	}
	care := &fakeCare{}
	if code, _, errOut := runWith(t, Deps{Care: care}, "server", "support", "--output", good, "--parts", parts); code != ExitOK || care.got != "collected" {
		t.Errorf("code=%d, parts %q\n%s", code, care.got, errOut)
	}
	if content, err := os.ReadFile(good); err != nil || string(content) != "the bundle" { // #nosec G304 -- a file of this test
		t.Errorf("%q %v", content, err)
	}
	if code, _, _ := runWith(t, Deps{Care: &fakeCare{}}, "server", "support", "--output", good); code != ExitError {
		t.Error("an existing file was replaced")
	}
	if code, _, _ := runWith(t, Deps{Care: &fakeCare{err: errors.New("a secret is in it")}}, "server", "support", "-o", bad); code != ExitError {
		t.Error("the error is gone")
	}
	if _, err := os.Stat(bad); err == nil {
		t.Error("a file with a secret was left behind")
	}
	if code, _, errOut := runWith(t, Deps{Care: &fakeCare{}}, "server", "support"); code != ExitError || !strings.Contains(errOut, "--output") {
		t.Errorf("no name: code=%d %s", code, errOut)
	}
	if code, _, _ := runWith(t, Deps{Care: &fakeCare{}}, "server", "support", "-o", "-", "--parts", filepath.Join(dir, "none")); code != ExitError {
		t.Error("missing parts were accepted")
	}
}

// A mistake in the settings may be what developers look for.
func TestServerSupportWorksWithBrokenSettings(t *testing.T) {
	broken := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(broken, []byte("nonsense: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	care := &fakeCare{}
	code, out, _ := runWith(t, Deps{Care: care}, "server", "support", "-o", "-", "--config", broken)
	if code != ExitOK || out != "the bundle" || care.problem == nil || care.got != "nothing" {
		t.Errorf("code=%d %q %v", code, out, care.problem)
	}
}

func TestServerBackupAndRestore(t *testing.T) {
	file := filepath.Join(t.TempDir(), "copy")
	code, _, errOut := runWith(t, Deps{Care: &fakeCare{}}, "server", "backup", file)
	if code != ExitOK || errOut != "format 15\nsha256 abc\n" {
		t.Errorf("code=%d %q", code, errOut)
	}
	care := &fakeCare{}
	if code, _, _ := runWith(t, Deps{Care: care}, "server", "restore", file); code != ExitOK || care.got != "the copy" {
		t.Errorf("code=%d %q", code, care.got)
	}
	if code, out, errOut := runWith(t, Deps{Care: &fakeCare{err: fs.ErrNotExist}}, "server", "backup", "-"); code != ExitOK || errOut != "format 0\n" || out != "" {
		t.Errorf("nothing to save: code=%d %q %q", code, out, errOut)
	}
	for _, args := range [][]string{{"backup", "-"}, {"restore", file}} {
		if code, _, _ := runWith(t, Deps{Care: &fakeCare{err: errors.New("no")}}, append([]string{"server"}, args...)...); code != ExitError {
			t.Errorf("%v: code=%d", args, code)
		}
	}
}

func TestServerTakeOverSaysWhatIsMissing(t *testing.T) {
	from := domain.QueueOverview{Jobs: map[domain.JobState]int64{domain.JobDone: 3, domain.JobQueued: 4}, Channels: 2, Refused: 1, Held: true,
		Unsent: domain.UnsentTotal{Streams: 1, Segments: 1, Bytes: 5_000_000}}
	care := &fakeCare{taken: TakenOver{Whole: true, From: from}}
	code, out, _ := runWith(t, Deps{Care: care}, "server", "take-over", "/old")
	if code != ExitOK || care.got != "/old" {
		t.Errorf("code=%d %q", code, care.got)
	}
	for _, want := range []string{"7 jobs, 2 watched channels", "1 refused", "on hold", "NOT taken over", "Do not start the old server"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if _, out, _ := runWith(t, Deps{Care: &fakeCare{taken: TakenOver{Uploads: 6}}}, "server", "take-over", "/old"); !strings.Contains(out, "6 uploads that were cut off") {
		t.Errorf("partly: %s", out)
	}
	if code, _, _ := runWith(t, Deps{Care: &fakeCare{err: errors.New("no")}}, "server", "take-over", "/old"); code != ExitError {
		t.Error("the error is gone")
	}
}

func TestServerInitHidesWhatIsTyped(t *testing.T) {
	setup, prompt, care := &fakeSetup{}, &fakePrompt{secrets: []string{" AK ", "SK", "TOKEN"}, lines: []string{"123456789"}}, &fakeCare{created: true}
	code, out, errOut := runWith(t, Deps{Setup: setup, Prompt: prompt, Care: care}, "server", "init")
	if code != ExitOK || care.token != "TOKEN" || care.admin != 123456789 || !strings.Contains(out, "3 to 6 minutes") {
		t.Errorf("code=%d %+v\n%s%s", code, care, out, errOut)
	}
	for _, secret := range []string{"AK", "SK", "TOKEN"} {
		if strings.Contains(strings.ReplaceAll(out, "archive.org", ""), secret) {
			t.Errorf("%q was printed:\n%s", secret, out)
		}
	}
}

// Everything can wait.
func TestServerInitLeavesAnswersForLater(t *testing.T) {
	prompt, care := &fakePrompt{secrets: []string{"", ""}}, &fakeCare{}
	if code, out, _ := runWith(t, Deps{Setup: &fakeSetup{}, Prompt: prompt, Care: care}, "server", "init"); code != ExitOK || care.token != "" ||
		!strings.Contains(out, "No keys were stored") || !strings.Contains(out, "No bot was set up") {
		t.Errorf("later: code=%d\n%s", code, out)
	}
	if code, _, _ := runWith(t, Deps{Setup: &fakeSetup{}, Prompt: &fakePrompt{}, Care: &fakeCare{}}, "server", "init", "--non-interactive"); code != ExitOK {
		t.Error("it asked although it must not")
	}
	prompt = &fakePrompt{secrets: []string{"", "TOKEN"}, lines: []string{""}}
	if code, out, _ := runWith(t, Deps{Setup: &fakeSetup{}, Prompt: prompt, Care: &fakeCare{}}, "server", "init"); code != ExitOK || !strings.Contains(out, "stays off until") {
		t.Errorf("no user: code=%d\n%s", code, out)
	}
	prompt = &fakePrompt{secrets: []string{"", "TOKEN"}, lines: []string{"5"}}
	if code, out, _ := runWith(t, Deps{Setup: &fakeSetup{}, Prompt: prompt, Care: &fakeCare{saveErr: ErrBotSettings}}, "server", "init"); code != ExitOK || !strings.Contains(out, "stays off until") {
		t.Errorf("own section: code=%d\n%s", code, out)
	}
}

func TestServerInitStopsAtAMistake(t *testing.T) {
	for name, deps := range map[string]Deps{
		"no secret key": {Setup: &fakeSetup{}, Prompt: &fakePrompt{secrets: []string{"AK", ""}}, Care: &fakeCare{}},
		"a name":        {Setup: &fakeSetup{}, Prompt: &fakePrompt{secrets: []string{"", "TOKEN"}, lines: []string{"@me"}}, Care: &fakeCare{}},
		"wrong token":   {Setup: &fakeSetup{}, Prompt: &fakePrompt{secrets: []string{"", "x"}, lines: []string{"5"}}, Care: &fakeCare{saveErr: errors.New("no token")}},
		"no input":      {Setup: &fakeSetup{}, Prompt: &fakePrompt{}, Care: &fakeCare{}},
		"no disk":       {Setup: &fakeSetup{}, Prompt: &fakePrompt{}, Care: &fakeCare{err: errors.New("disk full")}},
		"not wired":     {Care: &fakeCare{}},
	} {
		if code, out, _ := runWith(t, deps, "server", "init"); code != ExitError {
			t.Errorf("%s: code=%d\n%s", name, code, out)
		}
	}
}

func TestServerCommandsAreListed(t *testing.T) {
	_, out, _ := runWith(t, Deps{}, "server", "--help")
	if missing := slices.DeleteFunc([]string{"status", "support", "take-over", "init", "backup", "restore"}, func(name string) bool {
		return strings.Contains(out, "\n  "+name)
	}); len(missing) != 0 {
		t.Errorf("missing %v in\n%s", missing, out)
	}
}
