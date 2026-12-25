package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func loadPauses(t *testing.T, text string) (Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(path)
	return cfg, err
}

func TestSitePauses(t *testing.T) {
	t.Parallel()

	cfg, err := loadPauses(t, "rate_limit:\n  sleep_min: 3m\n  sleep_max: 6m\n  sites:\n    twitch.tv: {sleep_min: 5s, sleep_max: 15s}\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.RateLimit.Sites["twitch.tv"]; got.SleepMin.Std() != 5*time.Second || got.SleepMax.Std() != 15*time.Second {
		t.Errorf("pause of twitch.tv = %+v", got)
	}
	if cfg.RateLimit.SleepMin.Std() != 3*time.Minute {
		t.Errorf("general pause = %+v", cfg.RateLimit)
	}
	for name, tt := range map[string]struct{ sites, want string }{
		"shorter maximum": {"twitch.tv: {sleep_min: 15s, sleep_max: 5s}", "sleep_min is greater"},
		"only a minimum":  {"twitch.tv: {sleep_min: 15s}", "sleep_min is greater"},
		"a link":          {`"https://twitch.tv": {sleep_max: 5s}`, "name of a site"},
		"no domain":       {"twitch: {sleep_max: 5s}", "name of a site"},
		"misspelled":      {"twitch.tv: {sleepmin: 5s}", "sleepmin"},
	} {
		_, err := loadPauses(t, "rate_limit:\n  sites:\n    "+tt.sites+"\n")
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: error = %v, want ErrInvalid with %q", name, err, tt.want)
		}
	}
}

func TestTwitchLiveSetting(t *testing.T) {
	t.Parallel()

	if got := Default().Twitch.Live; got != TwitchPastBroadcast {
		t.Errorf("default = %q", got)
	}
	cfg, err := loadPauses(t, "twitch:\n  live: record\n")
	if err != nil || cfg.Twitch.Live != TwitchRecord {
		t.Errorf("record = %+v, %v", cfg.Twitch, err)
	}
	if _, err := loadPauses(t, "twitch:\n  live: always\n"); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown value = %v, want ErrInvalid", err)
	}
}
