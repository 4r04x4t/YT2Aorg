package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// missingParts are the checks of a computer where only yt-dlp and Deno are there.
func missingParts() []CheckItem {
	return []CheckItem{
		{Name: "yt-dlp", OK: true, Detail: "2026.12.08"},
		{Name: "deno", OK: true, Detail: "2.9.1"},
		{Name: "Internet Archive keys", Detail: "english", Hint: "english", DetailKey: "check.keys_missing_detail",
			HintKey: "check.keys_missing_hint_web", Args: []string{"command", "yt2aorg setup --skip-tools"}},
		{Name: "ffmpeg", Detail: "english", DetailKey: "check.not_found", HintKey: "check.setup_hint", Args: []string{"command", "apt install ffmpeg"}},
		{Name: "work directory", OK: true, Detail: "english", DetailKey: "check.space_ok", Args: []string{"free", "20 GB", "dir", "/work"}},
	}
}

// The setup page asks for one step only. That step must not end like a failure.
func TestOneStepOfTheSetupIsNoFailure(t *testing.T) {
	t.Parallel()

	setup := func(items []CheckItem, args ...string) (int, string) {
		t.Helper()
		deps := Deps{Setup: &fakeSetup{}, Checker: fakeChecker{items: items},
			Prompt: &fakePrompt{lines: []string{"ACCESSKEY1"}, secrets: []string{"SECRETKEY1"}}}
		code, out, _ := runWith(t, deps, append([]string{"setup"}, args...)...)
		return code, out
	}
	code, out := setup(missingParts(), "--skip-keys")
	if code != ExitOK || !strings.Contains(out, "Done.") || !strings.Contains(out, "apt install ffmpeg") || strings.Contains(out, "is ready") {
		t.Errorf("only the tools: code %d\n%s", code, out)
	}
	if code, out := setup(missingParts(), "--skip-keys", "--non-interactive"); code != ExitIncomplete {
		t.Errorf("a script: code %d\n%s", code, out) // the installers rely on it
	}
	if code, out := setup(missingParts()); code != ExitIncomplete {
		t.Errorf("the whole setup: code %d\n%s", code, out)
	}
	if code, out := setup(missingParts(), "--skip-tools"); code != ExitIncomplete {
		t.Errorf("keys that are still missing afterwards: code %d\n%s", code, out)
	}
	broken := missingParts()
	broken[0].OK = false
	if code, out := setup(broken, "--skip-keys"); code != ExitIncomplete {
		t.Errorf("a tool that is still missing afterwards: code %d\n%s", code, out)
	}
	if code, out := setup(missingParts()[:2], "--skip-keys"); code != ExitOK || !strings.Contains(out, "is ready") {
		t.Errorf("nothing is missing: code %d\n%s", code, out)
	}
}

func TestChecksInTheLanguageOfTheUser(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"check"}, {"setup", "--skip-keys"}} {
		_, out, _ := runWith(t, Deps{Lang: "hu", Setup: &fakeSetup{}, Prompt: &fakePrompt{}, Checker: fakeChecker{items: missingParts()}}, args...)
		for _, want := range []string{"archive.org-kulcsok", "nem található", "futtassa ezt a parancsot: apt install ffmpeg", "20 GB szabad itt: /work", "Beállítások"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v: %q is missing:\n%s", args, want, out)
			}
		}
		if strings.Contains(out, "english") {
			t.Errorf("%v: an English text:\n%s", args, out)
		}
	}
	status := setupStatus()
	status.Checks = missingParts()
	_, _, out, _ := serveWith(t, "hu", status)
	if !strings.Contains(out, "HIBA ffmpeg: nem található\njavítás: futtassa ezt a parancsot: apt install ffmpeg\n") || strings.Contains(out, "english") {
		t.Errorf("serve:\n%s", out)
	}
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Internet Archive keys", "work directory", "cookies file", "config file", "storage cap", "data cap", "RAM disk"} {
		if got := CheckName(bundle, "hu", name); got == name || strings.HasPrefix(got, "check.") {
			t.Errorf("%s = %s", name, got)
		}
	}
}

// As root, `yt2aorg setup` stores the keys of root and not those of the service.
func TestCommandsTellAboutTheService(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	deps := Deps{
		Setup: &fakeSetup{}, Prompt: &fakePrompt{lines: []string{"ACCESSKEY1"}, secrets: []string{"SECRETKEY1"}},
		Checker: fakeChecker{},
		Paths: func() (config.Paths, error) {
			return config.Paths{Config: dir, Data: filepath.Join(dir, "data"), Work: dir, Bin: dir}, nil
		},
		ServiceCommand: func(paths config.Paths, args ...string) string {
			if filepath.Base(paths.Data) != "data" {
				t.Errorf("paths = %+v", paths)
			}
			return "sudo -u yt2aorg yt2aorg " + strings.Join(args, " ")
		},
		NewJobs: func(context.Context, config.Config, config.Paths) (JobService, error) { return &fakeJobService{}, nil },
	}
	for command, args := range map[string][]string{
		"setup": {"setup"}, "check": {"check"}, "jobs add": {"jobs", "add", "https://www.youtube.com/watch?v=aaaaaaaaaaa"},
	} {
		code, _, errOut := runWith(t, deps, args...)
		if code != ExitOK || !strings.Contains(errOut, "\n  sudo -u yt2aorg yt2aorg "+command+"\n") {
			t.Errorf("%s: code %d, stderr:\n%s", command, code, errOut)
		}
	}
	deps.ServiceCommand = func(config.Paths, ...string) string { return "" }
	if _, _, errOut := runWith(t, deps, "check"); errOut != "" {
		t.Errorf("without a service: %s", errOut)
	}
}

func TestServeOffersWhatWorksHere(t *testing.T) {
	t.Parallel()

	for _, lang := range []string{"en", "hu"} {
		_, _, out, _ := serveWith(t, lang, setupStatus())
		if strings.Contains(out, "jobs add") {
			t.Errorf("%s: a command that would use another queue than the page:\n%s", lang, out)
		}
		_, _, out, _ = serveWith(t, lang, ServerStatus{Ready: true, BotReason: "no_users", WebReason: "disabled",
			JobsCommand: "sudo x jobs add", ChannelsCommand: "sudo x channels add"})
		if !strings.Contains(out, "\n  sudo x jobs add <link>\n  sudo x channels add <link> --collection") {
			t.Errorf("%s: the commands are missing:\n%s", lang, out)
		}
	}
}
