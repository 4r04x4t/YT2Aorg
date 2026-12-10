package i18n

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
)

func mustLoadEmbedded(t *testing.T) *Bundle {
	t.Helper()
	b, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	return b
}

func TestLoadShipsSupportedLanguages(t *testing.T) {
	b := mustLoadEmbedded(t)
	if got, want := b.Languages(), Supported(); !slices.Equal(got, want) {
		t.Fatalf("Languages() = %v, want Supported() = %v", got, want)
	}
}

// catalogDiff lists every key that exists in only one of the catalogs and
// every key whose placeholder sets differ.
func catalogDiff(ref, other map[string]string) []string {
	var diffs []string
	for key, msg := range ref {
		otherMsg, ok := other[key]
		if !ok {
			diffs = append(diffs, "missing key "+key)
			continue
		}
		want, got := sortedPlaceholders(msg), sortedPlaceholders(otherMsg)
		if !slices.Equal(want, got) {
			diffs = append(diffs, fmt.Sprintf("key %s: placeholders %v, want %v", key, got, want))
		}
	}
	for key := range other {
		if _, ok := ref[key]; !ok {
			diffs = append(diffs, "extra key "+key)
		}
	}
	sort.Strings(diffs)
	return diffs
}

func sortedPlaceholders(msg string) []string {
	p := placeholders(msg)
	slices.Sort(p)
	return p
}

func TestCatalogDiffDetectsMismatches(t *testing.T) {
	ref := map[string]string{"a": "{x} {y}", "b": "B", "c": "{z}"}
	other := map[string]string{"a": "{y}", "c": "{z}", "d": "D"}
	want := []string{
		"extra key d",
		"key a: placeholders [y], want [x y]",
		"missing key b",
	}
	if got := catalogDiff(ref, other); !slices.Equal(got, want) {
		t.Fatalf("catalogDiff() = %q, want %q", got, want)
	}
}

func TestCatalogsHaveSameKeysAndPlaceholders(t *testing.T) {
	b := mustLoadEmbedded(t)
	ref := b.catalogs[Fallback]
	for _, lang := range b.Languages() {
		if lang == Fallback {
			continue
		}
		for _, d := range catalogDiff(ref, b.catalogs[lang]) {
			t.Errorf("%s.json: %s", lang, d)
		}
	}
}

func TestCatalogMessagesAreWellFormed(t *testing.T) {
	b := mustLoadEmbedded(t)
	for _, lang := range b.Languages() {
		for key, msg := range b.catalogs[lang] {
			if strings.TrimSpace(msg) == "" {
				t.Errorf("%s.json: key %s has an empty message", lang, key)
			}
			if strings.Count(msg, "{") != strings.Count(msg, "}") {
				t.Errorf("%s.json: key %s has unbalanced braces: %q", lang, key, msg)
			}
			if strings.Count(msg, "{") != countPlaceholderUses(msg) {
				t.Errorf("%s.json: key %s has a malformed placeholder: %q", lang, key, msg)
			}
		}
	}
}

func countPlaceholderUses(msg string) int {
	n := 0
	for {
		start, end, _ := nextPlaceholder(msg)
		if start < 0 {
			return n
		}
		n++
		msg = msg[end:]
	}
}

func TestCatalogPluralKeysAreComplete(t *testing.T) {
	b := mustLoadEmbedded(t)
	for _, lang := range b.Languages() {
		catalog := b.catalogs[lang]
		for key := range catalog {
			base, ok := strings.CutSuffix(key, "."+pluralOne)
			if !ok {
				continue
			}
			if _, ok := catalog[base+"."+pluralOther]; !ok {
				t.Errorf("%s.json: %s has no %s.other", lang, key, base)
			}
		}
	}
}

// requiredKeys are the shared messages planned for the bot and the dashboard
// (milestones A1 and A3); the CLI's own cli.* keys are checked by
// TestEveryCLIMessageIsTranslated in internal/cli.
var requiredKeys = []string{
	"archive.resolving", "archive.found.other", "archive.no_videos", "archive.item",
	"archive.checking", "archive.skipped", "archive.downloading", "archive.download_progress",
	"archive.downloaded", "archive.uploading", "archive.upload_progress", "archive.verifying",
	"archive.done", "archive.dry_run", "archive.cleanup", "archive.retry", "archive.failed",
	"archive.summary",
	"error.bot_check", "error.age_restricted", "error.members_only", "error.unavailable",
	"error.needs_space", "error.incomplete_download", "error.invalid_info",
	"error.unsupported_url", "error.ia_credentials", "error.ia_upload", "error.ia_verify_timeout",
	"error.tool_missing", "error.network", "error.unexpected", "error.cancelled",
	"check.title", "check.tool_ok", "check.tool_missing", "check.tool_hint", "check.keys_ok",
	"check.keys_missing", "check.keys_insecure", "check.disk", "check.disk_low",
	"check.all_ok", "check.problems.other",
	"setup.welcome", "setup.data_dir", "setup.installing", "setup.installed", "setup.updating",
	"setup.up_to_date", "setup.install_failed", "setup.checksum_mismatch",
	"setup.unsupported_platform", "setup.needs_python", "setup.ffmpeg_manual",
	"setup.ia_intro", "setup.ia_access_prompt", "setup.ia_secret_prompt", "setup.ia_keys_found",
	"setup.ia_keys_saved", "setup.ia_keys_rejected", "setup.overwrite_prompt", "setup.done",
	"prompt.yes", "prompt.no",
}

func TestCatalogsContainRequiredKeys(t *testing.T) {
	b := mustLoadEmbedded(t)
	for _, lang := range b.Languages() {
		for _, key := range requiredKeys {
			if _, ok := b.catalogs[lang][key]; !ok {
				t.Errorf("%s.json: required key %s missing", lang, key)
			}
		}
	}
}

func TestEmbeddedLookups(t *testing.T) {
	b := mustLoadEmbedded(t)
	url := map[string]string{"url": "https://youtu.be/jNQXAC9IVRw"}
	tests := []struct {
		name string
		got  string
		want string
	}{
		{"english error", b.T("en", "error.unsupported_url", url), "Unsupported link: https://youtu.be/jNQXAC9IVRw"},
		{"hungarian error", b.T("hu", "error.unsupported_url", url), "Nem támogatott hivatkozás: https://youtu.be/jNQXAC9IVRw"},
		{"english plural one", b.N("en", "check.problems", 1, nil), "1 problem found."},
		{"english plural other", b.N("en", "check.problems", 3, nil), "3 problems found."},
		{"hungarian plural", b.N("hu", "check.problems", 3, nil), "3 probléma található."},
		{"matched language", b.T(Match("hu-HU,hu;q=0.9"), "check.all_ok", nil), "Minden készen áll."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Fatalf("got %q, want %q", tt.got, tt.want)
			}
		})
	}
}
