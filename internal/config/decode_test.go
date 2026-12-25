package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func loadText(t *testing.T, text string) (Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(path)
	return cfg, err
}

// Whoever follows the guide word for word writes such lines.
func TestDottedNamesAreUnderstood(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{
		"nested":  "data_cap:\n  limit: 100GB\nweb:\n  public_url: https://archive.example.org\n  session_ttl: 48h\nthreads:\n  live: 2\n",
		"dotted":  "data_cap.limit: 100GB\nweb.public_url: https://archive.example.org\nweb.session_ttl: 48h\nthreads.live: 2\n",
		"both":    "web:\n  session_ttl: 48h\n\"web.public_url\": https://archive.example.org # the address\ndata_cap.limit: 100GB\nthreads: {live: 2}\n",
		"in turn": "data_cap.limit: 100GB\nweb.public_url: https://archive.example.org\nweb:\n  session_ttl: 48h\nthreads.live: 2\n",
	} {
		cfg, err := loadText(t, text)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if cfg.DataCap.Limit != 100_000_000_000 || cfg.DataCap.Period != PeriodMonth || cfg.Web.Origin() != "https://archive.example.org" ||
			cfg.Web.SessionTTL.Std().Hours() != 48 || cfg.Threads.Live != 2 || cfg.Threads.Downloads != 1 {
			t.Errorf("%s: cfg = %+v", name, cfg)
		}
	}
	if cfg, err := loadText(t, "web.enabled: false\n"); err != nil || cfg.Web.Enabled {
		t.Errorf("web.enabled: %v %v", cfg.Web.Enabled, err)
	}
}

func TestProblemsBesidesDottedNamesAreNamed(t *testing.T) {
	t.Parallel()

	for text, want := range map[string][2]string{ // what the message says, and what it does not
		"data_cap.limit: 1GB\nstrems: mux\n":                     {"line 2: field strems not found", "data_cap.limit"},
		"data_cap.limit: much\n":                                 {"much", "line "},
		"data_cap.size: 1GB\n":                                   {"field size not found", "line "},
		"unknown.name: 1\n":                                      {"field unknown not found", "line "},
		"data_cap:\n  limit: 1GB\ndata_cap.limit: 2GB\n":         {"already defined", "2GB"},
		"streams: mux\nstreams.x: 1\n":                           {"streams", "nothing"},
		"a: [\n":                                                 {"yaml", "nothing"},
		"- data_cap.limit: 1GB\n":                                {"cannot unmarshal", "nothing"},
		"data_cap.limit: 1GB\nweb.listen: 0.0.0.0:8091\n":        {"web.listen", "unmarshal"},
		"web.public_url: http://archive.example.org\nreserve: 1": {"web.public_url", "unmarshal"},
	} {
		_, err := loadText(t, text)
		if err == nil || !strings.Contains(err.Error(), want[0]) || strings.Contains(err.Error(), want[1]) {
			t.Errorf("%q: %v; want %q and not %q", text, err, want[0], want[1])
		}
	}
}

func TestHomeInPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg, err := loadText(t, "cookies: ~/cookies.txt\nwork_dir: '~'\nramdisk: ~/ram\nserver.database: /srv/~/jobs.sqlite\ntelegram: {token_file: ~x/token}\n")
	if err != nil {
		t.Fatal(err)
	}
	for got, want := range map[string]string{
		cfg.Cookies: filepath.Join(home, "cookies.txt"), cfg.WorkDir: home, cfg.RAMDisk: filepath.Join(home, "ram"),
		cfg.Server.Database: "/srv/~/jobs.sqlite", cfg.Telegram.TokenFile: "~x/token",
	} {
		if got != want {
			t.Errorf("path = %s, want %s", got, want)
		}
	}
	if runtime.GOOS != "windows" {
		t.Setenv("HOME", "")
		if cfg, err := loadText(t, "cookies: ~/cookies.txt\n"); err != nil || cfg.Cookies != "~/cookies.txt" {
			t.Errorf("without a home: %s %v", cfg.Cookies, err)
		}
	}
}
