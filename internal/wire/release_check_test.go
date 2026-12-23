package wire

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const releaseChangelog = `# Changelog

## [Unreleased]

## [1.2.0] - 2026-12-20

### Added

- A feature people can use.

## [1.1.0] - 2026-11-01

- An older note.

## [1.0.0]

- A section without a date.

[Unreleased]: https://example.com/compare/v1.2.0...HEAD
`

// releaseRepo is a small git repository that holds the release scripts.
type releaseRepo struct {
	t   *testing.T
	dir string
	env []string
}

func newReleaseRepo(t *testing.T) *releaseRepo {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the release scripts are POSIX shell and run on the owner's machine and on Linux in CI")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	// A git hook exports GIT_* variables that point at the real repository.
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "GIT_") })
	repo := &releaseRepo{t: t, dir: t.TempDir(), env: append(env,
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)}
	for _, name := range []string{"release-check.sh", "changelog-extract.sh"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "scripts", name)) // #nosec G304 -- fixed repository scripts
		if err != nil {
			t.Fatal(err)
		}
		repo.write(filepath.Join("scripts", name), string(data))
	}
	repo.write("CHANGELOG.md", releaseChangelog)
	repo.git("init", "-q")
	repo.git("add", ".")
	repo.git("commit", "-q", "-m", "chore: release")
	return repo
}

func (r *releaseRepo) write(name, content string) {
	r.t.Helper()
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := root.WriteFile(name, []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *releaseRepo) git(args ...string) {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "git", args...) // #nosec G204 -- fixed test arguments
	cmd.Dir, cmd.Env = r.dir, r.env
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// check runs release-check.sh and returns its notes, messages and success.
func (r *releaseRepo) check(args ...string) (notes, messages string, ok bool) {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "sh", append([]string{"scripts/release-check.sh"}, args...)...) // #nosec G204 -- fixed test arguments
	var stdout, stderr strings.Builder
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = r.dir, r.env, &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err == nil
}

func TestReleaseCheckPrintsTheNotesOfAReleasableVersion(t *testing.T) {
	t.Parallel()

	repo := newReleaseRepo(t)
	for _, version := range []string{"1.2.0", "v1.2.0"} {
		notes, messages, ok := repo.check(version)
		if !ok || !strings.Contains(notes, "A feature people can use.") ||
			strings.Contains(notes, "older note") || !strings.Contains(messages, "v1.2.0") {
			t.Fatalf("%s: ok=%t notes=%q messages=%q", version, ok, notes, messages)
		}
	}

	// The release workflow runs the same check on the pushed tag.
	repo.git("tag", "-a", "v1.2.0", "-m", "v1.2.0")
	if notes, messages, ok := repo.check("v1.2.0"); !ok || notes == "" {
		t.Fatalf("tagged commit: ok=%t messages=%q", ok, messages)
	}
}

func TestReleaseCheckRejectsWhatCannotBeReleased(t *testing.T) {
	t.Parallel()

	repo := newReleaseRepo(t)
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"no version", nil, "VERSION=x.y.z"},
		{"empty version", []string{""}, "VERSION=x.y.z"},
		{"two numbers", []string{"1.2"}, "not a version"},
		{"four numbers", []string{"1.2.0.1"}, "not a version"},
		{"leading zero", []string{"1.02.0"}, "not a version"},
		{"words", []string{"v1.x.0"}, "not a version"},
		{"line break", []string{"1.2.0\n9"}, "not a version"},
		{"missing section", []string{"1.3.0"}, "## [1.3.0] - "},
		{"section without date", []string{"1.0.0"}, "## [1.0.0] - "},
	} {
		notes, messages, ok := repo.check(test.args...)
		if ok || notes != "" || !strings.Contains(messages, test.want) {
			t.Errorf("%s: ok=%t notes=%q messages=%q, want %q", test.name, ok, notes, messages, test.want)
		}
	}
}

func TestReleaseCheckRejectsADirtyTreeAndAUsedTag(t *testing.T) {
	t.Parallel()

	repo := newReleaseRepo(t)
	repo.write("forgotten.go", "package forgotten\n")
	if _, messages, ok := repo.check("1.2.0"); ok || !strings.Contains(messages, "forgotten.go") {
		t.Fatalf("untracked file: ok=%t messages=%q", ok, messages)
	}
	repo.git("add", "forgotten.go")
	if _, messages, ok := repo.check("1.2.0"); ok || !strings.Contains(messages, "forgotten.go") {
		t.Fatalf("staged file: ok=%t messages=%q", ok, messages)
	}

	repo.git("tag", "v1.2.0")
	repo.git("commit", "-q", "-m", "feat: more")
	if _, messages, ok := repo.check("1.2.0"); ok || !strings.Contains(messages, "v1.2.0 already") {
		t.Fatalf("used tag: ok=%t messages=%q", ok, messages)
	}
}
