package cli

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/config"
)

type fakeChecker struct {
	items []CheckItem
	err   error
}

func (f fakeChecker) Check(context.Context, config.Paths) ([]CheckItem, error) { return f.items, f.err }

type fakeSetup struct {
	installed  bool
	installErr error
	savedKeys  [2]string
	saveErr    error
	hasKeys    bool
}

func (f *fakeSetup) InstallTools(_ context.Context, _ config.Paths, progress func(string)) error {
	progress("installing yt-dlp")
	f.installed = true
	return f.installErr
}

func (f *fakeSetup) HasCredentials() bool { return f.hasKeys }

func (f *fakeSetup) SaveCredentials(_ context.Context, access, secret string) (string, error) {
	f.savedKeys = [2]string{access, secret}
	return "/home/u/.config/internetarchive/ia.ini", f.saveErr
}

type fakePrompt struct {
	lines   []string
	secrets []string
	asked   []string
}

func (p *fakePrompt) Line(_ context.Context, q string) (string, error) {
	p.asked = append(p.asked, q)
	if len(p.lines) == 0 {
		return "", errors.New("no input")
	}
	v := p.lines[0]
	p.lines = p.lines[1:]
	return v, nil
}

func (p *fakePrompt) Secret(_ context.Context, q string) (string, error) {
	p.asked = append(p.asked, q)
	if len(p.secrets) == 0 {
		return "", errors.New("no input")
	}
	v := p.secrets[0]
	p.secrets = p.secrets[1:]
	return v, nil
}

func runWith(t *testing.T, deps Deps, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	dir := t.TempDir()
	if deps.Lang == "" {
		deps.Lang = "en"
	}
	if deps.Paths == nil {
		deps.Paths = func() (config.Paths, error) { return config.Paths{Config: dir, Data: dir, Work: dir, Bin: dir}, nil }
	}
	code := Execute(context.Background(), args, &out, &errOut, testInfo, deps)
	return code, out.String(), errOut.String()
}

func TestCheckCommand(t *testing.T) {
	ok := []CheckItem{{Name: "yt-dlp", OK: true, Detail: "2026.10.26"}, {Name: "Internet Archive keys", OK: true, Detail: "from ia.ini"}}
	code, out, _ := runWith(t, Deps{Checker: fakeChecker{items: ok}}, "check")
	if code != ExitOK || !strings.Contains(out, "yt-dlp") || !strings.Contains(out, "2026.10.26") || !strings.Contains(out, "ready") {
		t.Fatalf("code=%d out=%s", code, out)
	}

	bad := append(ok, CheckItem{Name: "ffmpeg", OK: false, Detail: "not found", Hint: "sudo apt install ffmpeg"})
	code, out, _ = runWith(t, Deps{Checker: fakeChecker{items: bad}}, "check")
	if code != ExitIncomplete || !strings.Contains(out, "sudo apt install ffmpeg") {
		t.Fatalf("code=%d out=%s", code, out)
	}

	warnOnly := append(ok, CheckItem{Name: "RAM disk", OK: false, Optional: true, Detail: "not available"})
	if code, _, _ = runWith(t, Deps{Checker: fakeChecker{items: warnOnly}}, "check"); code != ExitOK {
		t.Fatalf("optional failure should not fail: code=%d", code)
	}

	if code, _, _ = runWith(t, Deps{Checker: fakeChecker{err: errors.New("boom")}}, "check"); code != ExitError {
		t.Fatalf("code=%d", code)
	}
	if code, _, _ = runWith(t, Deps{}, "check"); code != ExitError {
		t.Fatalf("unwired check: code=%d", code)
	}
}

// The names of the checks are translated for people. Programs, such as the notebook for
// Google Colab, get the same names in every language.
func TestCheckForPrograms(t *testing.T) {
	items := []CheckItem{
		{Name: "yt-dlp", OK: true, Detail: "2026.10.26", Hint: "unused"}, {Name: "RAM disk", Optional: true, Detail: "none"},
		{Name: "Internet Archive keys", Detail: "rejected", Hint: "run setup"},
	}
	code, out, _ := runWith(t, Deps{Checker: fakeChecker{items: items}}, "check", "--json", "--lang", "hu")
	want := []outputLine{
		{Type: "check", Status: "ok", Reason: "yt-dlp", Text: "yt-dlp: 2026.10.26"},
		{Type: "check", Status: "warn", Reason: "RAM disk", Text: "RAM-lemez: none"},
		{Type: "check", Status: "fail", Reason: "Internet Archive keys", Text: "archive.org-kulcsok: rejected", Hint: "run setup"},
	}
	if got := jsonLines(t, out); code != ExitIncomplete || !reflect.DeepEqual(got, want) {
		t.Errorf("code %d\n%+v\nwant\n%+v", code, got, want)
	}
	if code, _, _ := runWith(t, Deps{Checker: fakeChecker{items: items[:2]}}, "check", "--json"); code != ExitOK {
		t.Errorf("code %d without a failure", code)
	}
}

func TestSetupInteractive(t *testing.T) {
	s := &fakeSetup{}
	p := &fakePrompt{lines: []string{"ACCESSKEY1"}, secrets: []string{"SECRETKEY1"}}
	deps := Deps{Setup: s, Prompt: p, Checker: fakeChecker{items: []CheckItem{{Name: "yt-dlp", OK: true}}}}
	code, out, errOut := runWith(t, deps, "setup")
	if code != ExitOK {
		t.Fatalf("code=%d out=%s err=%s", code, out, errOut)
	}
	if !s.installed || s.savedKeys != [2]string{"ACCESSKEY1", "SECRETKEY1"} {
		t.Errorf("setup = %+v", s)
	}
	if strings.Contains(out+errOut, "SECRETKEY1") {
		t.Error("secret key echoed")
	}
	if !strings.Contains(out, "archive.org/account/s3.php") || !strings.Contains(out, "ia.ini") {
		t.Errorf("out = %s", out)
	}
}

func TestSetupKeepsExistingKeys(t *testing.T) {
	s := &fakeSetup{hasKeys: true}
	p := &fakePrompt{lines: []string{"n"}}
	code, _, _ := runWith(t, Deps{Setup: s, Prompt: p, Checker: fakeChecker{}}, "setup")
	if code != ExitOK || s.savedKeys != [2]string{} {
		t.Fatalf("code=%d saved=%v", code, s.savedKeys)
	}
}

func TestSetupReplacesExistingKeysOnYes(t *testing.T) {
	s := &fakeSetup{hasKeys: true}
	p := &fakePrompt{lines: []string{"y", "NEWACCESS"}, secrets: []string{"NEWSECRET"}}
	if code, _, _ := runWith(t, Deps{Setup: s, Prompt: p, Checker: fakeChecker{}}, "setup"); code != ExitOK {
		t.Fatalf("code=%d", code)
	}
	if s.savedKeys[0] != "NEWACCESS" {
		t.Errorf("saved = %v", s.savedKeys)
	}
}

func TestSetupNonInteractive(t *testing.T) {
	s := &fakeSetup{}
	t.Setenv("IA_ACCESS_KEY_ID", "ENVACCESS")
	t.Setenv("IA_SECRET_ACCESS_KEY", "ENVSECRET")
	code, out, _ := runWith(t, Deps{Setup: s, Prompt: &fakePrompt{}, Checker: fakeChecker{}}, "setup", "--non-interactive", "--save-keys")
	if code != ExitOK || s.savedKeys != [2]string{"ENVACCESS", "ENVSECRET"} || strings.Contains(out, "ENVSECRET") {
		t.Fatalf("code=%d saved=%v out=%s", code, s.savedKeys, out)
	}
	s2 := &fakeSetup{}
	code, _, _ = runWith(t, Deps{Setup: s2, Prompt: &fakePrompt{}, Checker: fakeChecker{}}, "setup", "--non-interactive")
	if code != ExitOK || s2.savedKeys != [2]string{} {
		t.Fatalf("without --save-keys keys must not be written: %v", s2.savedKeys)
	}
}

func TestSetupNonInteractiveSaveKeysNeedsEnv(t *testing.T) {
	t.Setenv("IA_ACCESS_KEY_ID", "")
	t.Setenv("IA_SECRET_ACCESS_KEY", "")
	code, _, errOut := runWith(t, Deps{Setup: &fakeSetup{}, Prompt: &fakePrompt{}, Checker: fakeChecker{}}, "setup", "--non-interactive", "--save-keys")
	if code != ExitError || !strings.Contains(errOut, "IA_ACCESS_KEY_ID") {
		t.Fatalf("code=%d err=%s", code, errOut)
	}
}

func TestSetupFailures(t *testing.T) {
	tests := []struct {
		name string
		deps Deps
		args []string
	}{
		{name: "install fails", deps: Deps{Setup: &fakeSetup{installErr: errors.New("checksum mismatch")}, Prompt: &fakePrompt{}, Checker: fakeChecker{}}, args: []string{"setup", "--skip-keys"}},
		{name: "empty access key", deps: Deps{Setup: &fakeSetup{}, Prompt: &fakePrompt{lines: []string{"  "}}, Checker: fakeChecker{}}, args: []string{"setup", "--skip-tools"}},
		{name: "empty secret", deps: Deps{Setup: &fakeSetup{}, Prompt: &fakePrompt{lines: []string{"A"}, secrets: []string{""}}, Checker: fakeChecker{}}, args: []string{"setup", "--skip-tools"}},
		{name: "prompt error", deps: Deps{Setup: &fakeSetup{}, Prompt: &fakePrompt{}, Checker: fakeChecker{}}, args: []string{"setup", "--skip-tools"}},
		{name: "save fails", deps: Deps{Setup: &fakeSetup{saveErr: errors.New("disk full")}, Prompt: &fakePrompt{lines: []string{"A"}, secrets: []string{"S"}}, Checker: fakeChecker{}}, args: []string{"setup", "--skip-tools"}},
		{name: "not wired", deps: Deps{}, args: []string{"setup"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if code, _, _ := runWith(t, tt.deps, tt.args...); code != ExitError {
				t.Fatalf("code=%d", code)
			}
		})
	}
}

func TestSetupFinalCheckIncomplete(t *testing.T) {
	deps := Deps{Setup: &fakeSetup{hasKeys: true}, Prompt: &fakePrompt{lines: []string{"n"}},
		Checker: fakeChecker{items: []CheckItem{{Name: "ffmpeg", OK: false, Hint: "brew install ffmpeg"}}}}
	code, out, _ := runWith(t, deps, "setup", "--skip-tools")
	if code != ExitIncomplete || !strings.Contains(out, "brew install ffmpeg") {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestSetupAcceptsLocalizedYes(t *testing.T) {
	s := &fakeSetup{hasKeys: true}
	p := &fakePrompt{lines: []string{"i", "UJ"}, secrets: []string{"TITOK"}}
	if code, _, _ := runWith(t, Deps{Lang: "hu", Setup: s, Prompt: p, Checker: fakeChecker{}}, "setup", "--skip-tools"); code != ExitOK {
		t.Fatalf("code = %d", code)
	}
	if s.savedKeys[0] != "UJ" {
		t.Errorf("saved = %v", s.savedKeys)
	}
}
