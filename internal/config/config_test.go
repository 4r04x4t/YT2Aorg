package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseByteSize(t *testing.T) {
	tests := []struct {
		in      string
		want    ByteSize
		wantErr bool
	}{
		{in: "0", want: 0},
		{in: "1024", want: 1024},
		{in: "10GB", want: 10_000_000_000},
		{in: "10 GiB", want: 10 << 30},
		{in: "1.5TB", want: 1_500_000_000_000},
		{in: "500mib", want: 500 << 20},
		{in: "2k", want: 2000},
		{in: "3 KiB", want: 3 << 10},
		{in: " 7 B ", want: 7},
		{in: "", wantErr: true},
		{in: "-1GB", wantErr: true},
		{in: "ten", wantErr: true},
		{in: "5 parsecs", wantErr: true},
		{in: "99999999999999999999", wantErr: true},
		{in: "1e30TB", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseByteSize(tt.in)
			if tt.wantErr {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("err = %v, want ErrInvalid", err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("ParseByteSize(%q) = %d, %v; want %d", tt.in, got, err, tt.want)
			}
		})
	}
}

func TestByteSizeString(t *testing.T) {
	tests := map[ByteSize]string{0: "0 B", 999: "999 B", 1500: "1.5 kB", 10_000_000_000: "10.0 GB", 1_500_000_000_000: "1.5 TB"}
	for in, want := range tests {
		if got := in.String(); got != want {
			t.Errorf("%d.String() = %q, want %q", uint64(in), got, want)
		}
	}
}

func writeConfig(t *testing.T, content string, perm os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad(t *testing.T) {
	path := writeConfig(t, `
collection: my_collection
work_dir: /srv/yt2aorg/work
reserve: 2GB
max_work: 9GiB
data_cap:
  limit: 100GB
  period: month
proxy: socks5://127.0.0.1:9050
cookies: /etc/yt2aorg/cookies.txt
streams: separate
include_members_only: true
log:
  level: debug
  format: json
server:
  database: /srv/yt2aorg/jobs.sqlite
  lease: 3m
  heartbeat: 20s
  poll: 750ms
  backoff_base: 15s
  backoff_max: 10m
  max_attempts: 7
  retention: 168h
telegram:
  token_file: /srv/yt2aorg/telegram.token
  public_url: https://bot.example.test/telegram
  webhook_listen: 127.0.0.1:9090
  allow_generic_urls: true
  max_pending_previews: 8
  max_queued_jobs: 120
  max_entries_per_link: 40
  max_concurrent_resolves: 3
  resolve_timeout: 45s
  preview_ttl: 20m
  users:
    - id: 101
      role: admin
      language: en
    - id: 202
      role: user
      language: hu
`, 0o600)
	cfg, warn, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if warn != "" {
		t.Errorf("unexpected warning %q", warn)
	}
	want := Default()
	want.Collection = "my_collection"
	want.WorkDir = "/srv/yt2aorg/work"
	want.Reserve = 2_000_000_000
	want.MaxWork = 9 << 30
	want.DataCap.Limit = 100_000_000_000
	want.Proxy = "socks5://127.0.0.1:9050"
	want.Cookies = "/etc/yt2aorg/cookies.txt"
	want.Streams = "separate"
	want.IncludeMembersOnly = true
	want.Log = Log{Level: "debug", Format: "json"}
	want.Server = Server{
		Database:    "/srv/yt2aorg/jobs.sqlite",
		Lease:       Duration(3 * time.Minute),
		Heartbeat:   Duration(20 * time.Second),
		Poll:        Duration(750 * time.Millisecond),
		BackoffBase: Duration(15 * time.Second),
		BackoffMax:  Duration(10 * time.Minute),
		MaxAttempts: 7,
		Retention:   Duration(7 * 24 * time.Hour),
	}
	want.Telegram = Telegram{ //nolint:gosec // invented documentation-only path and IDs
		TokenFile:             "/srv/yt2aorg/telegram.token",
		PublicURL:             "https://bot.example.test/telegram",
		WebhookListen:         "127.0.0.1:9090",
		AllowGenericURLs:      true,
		MaxPendingPreviews:    8,
		MaxQueuedJobs:         120,
		MaxEntriesPerLink:     40,
		MaxConcurrentResolves: 3,
		ResolveTimeout:        Duration(45 * time.Second),
		PreviewTTL:            Duration(20 * time.Minute),
		Users: []TelegramUser{
			{ID: 101, Role: "admin", Language: "en"},
			{ID: 202, Role: "user", Language: "hu"},
		},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("cfg = %+v", cfg)
	}
}

func TestLoadMissingFileGivesDefaults(t *testing.T) {
	cfg, _, err := Load(filepath.Join(t.TempDir(), "absent.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Errorf("cfg = %+v, want defaults", cfg)
	}
	if cfg.Reserve != 1_000_000_000 || cfg.Streams != "mux" || cfg.DataCap.Period != PeriodMonth {
		t.Errorf("defaults = %+v", cfg)
	}
}

func TestLoadRejectsBadFiles(t *testing.T) {
	tests := map[string]string{ //nolint:gosec // invented documentation URLs and account IDs
		"unknown key":     "colection: typo\n",
		"bad size":        "reserve: lots\n",
		"bad period":      "data_cap:\n  limit: 1GB\n  period: fortnight\n",
		"bad streams":     "streams: transcode\n",
		"bad proxy":       "proxy: ftp://example.com\n",
		"proxy no host":   "proxy: http://\n",
		"not yaml":        "collection: [\n",
		"bad collection":  "collection: \"has spaces\"\n",
		"bad log level":   "log:\n  level: trace\n",
		"bad log format":  "log:\n  format: xml\n",
		"bad preview cap": "telegram:\n  max_pending_previews: 0\n",
		"bad queue cap":   "telegram:\n  max_queued_jobs: -1\n",
		"bad entry cap":   "telegram:\n  max_entries_per_link: 0\n",
		"bad resolve cap": "telegram:\n  max_concurrent_resolves: 0\n",
		"bad resolve ttl": "telegram:\n  resolve_timeout: 0s\n",
		"bad preview ttl": "telegram:\n  preview_ttl: 0s\n",
		"bad retention":   "server:\n  retention: -1s\n",
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			_, _, err := Load(writeConfig(t, content, 0o600))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestLoadErrorNeverShowsProxyPassword(t *testing.T) {
	_, _, err := Load(writeConfig(t, "proxy: ftp://user:s3cret@example.com\n", 0o600))
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadWarnsOnReadableFileWithSecrets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	path := writeConfig(t, "proxy: http://user:pw@proxy.example:8080\n", 0o644)
	_, warn, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warn, "chmod 600") || strings.Contains(warn, "pw@") {
		t.Errorf("warn = %q", warn)
	}
}

func TestLoadUnreadable(t *testing.T) {
	if _, _, err := Load(t.TempDir()); err == nil {
		t.Fatal("loading a directory should fail")
	}
}

func TestRedactURL(t *testing.T) {
	tests := map[string]string{ //nolint:gosec // fake credentials that test redaction
		"http://user:pw@host:1": "http://user:****@host:1",
		"socks5://host:9050":    "socks5://host:9050",
		"http://onlyuser@host":  "http://onlyuser@host",
		"::not a url::":         "****",
		"":                      "",
	}
	for in, want := range tests {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadThreadsAndRateLimits(t *testing.T) {
	cfg, _, err := Load(writeConfig(t, `
threads:
  downloads: 2
  uploads: 3
  fragments: 8
  live: 4
rate_limit:
  download: 5MB
  upload: 2MiB
  sleep_requests: 750ms
  sleep_min: 5s
  sleep_max: 30s
`, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	th, rl := cfg.Threads, cfg.RateLimit
	if th.Downloads != 2 || th.Uploads != 3 || th.Fragments != 8 || th.Live != 4 {
		t.Errorf("threads = %+v", th)
	}
	if rl.Download != 5_000_000 || rl.Upload != 2<<20 || rl.SleepRequests.String() != "750ms" ||
		rl.SleepMin.String() != "5s" || rl.SleepMax.String() != "30s" {
		t.Errorf("rate_limit = %+v", rl)
	}
}

func TestThreadAndRateLimitDefaults(t *testing.T) {
	d := Default()
	if d.Threads != (Threads{Downloads: 1, Uploads: 1, Fragments: 1, Live: 1}) {
		t.Errorf("threads defaults = %+v", d.Threads)
	}
	if d.RateLimit.Download != 0 || d.RateLimit.SleepRequests.String() != "1s" ||
		d.RateLimit.SleepMin.String() != "5s" || d.RateLimit.SleepMax.String() != "15s" {
		t.Errorf("rate_limit defaults = %+v", d.RateLimit)
	}
}

func TestServerDefaults(t *testing.T) {
	server := Default().Server
	if server.Database != "" || server.Lease.String() != "2m0s" ||
		server.Heartbeat.String() != "30s" || server.Poll.String() != "1s" ||
		server.BackoffBase.String() != "30s" || server.BackoffMax.String() != "30m0s" ||
		server.MaxAttempts != 5 {
		t.Fatalf("server defaults = %+v", server)
	}
	telegram := Default().Telegram
	if telegram.WebhookListen != "127.0.0.1:8090" || telegram.TokenFile != "" ||
		telegram.PublicURL != "" || len(telegram.Users) != 0 {
		t.Fatalf("telegram defaults = %+v", telegram)
	}
}

func TestLoadRejectsInvalidServerConfig(t *testing.T) {
	tests := map[string]string{
		"zero lease":        "server:\n  lease: 0s\n",
		"heartbeat lease":   "server:\n  heartbeat: 2m\n",
		"zero poll":         "server:\n  poll: 0s\n",
		"zero base":         "server:\n  backoff_base: 0s\n",
		"base above max":    "server:\n  backoff_base: 2m\n  backoff_max: 1m\n",
		"zero attempts":     "server:\n  max_attempts: 0\n",
		"too many attempts": "server:\n  max_attempts: 101\n",
		"bad duration":      "server:\n  lease: later\n",
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			_, _, err := Load(writeConfig(t, content, 0o600))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestLoadRejectsInvalidTelegramConfig(t *testing.T) {
	tests := map[string]string{ //nolint:gosec // invented documentation URLs and account IDs
		"no admin":        "telegram:\n  users:\n    - id: 1\n      role: user\n",
		"zero ID":         "telegram:\n  users:\n    - id: 0\n      role: admin\n",
		"bad role":        "telegram:\n  users:\n    - id: 1\n      role: owner\n",
		"duplicate ID":    "telegram:\n  users:\n    - id: 1\n      role: admin\n    - id: 1\n      role: user\n",
		"bad language":    "telegram:\n  users:\n    - id: 1\n      role: admin\n      language: de\n",
		"http webhook":    "telegram:\n  public_url: http://bot.example.test/hook\n  users:\n    - id: 1\n      role: admin\n",
		"credential URL":  "telegram:\n  public_url: https://token@bot.example.test/hook\n  users:\n    - id: 1\n      role: admin\n",
		"bad listen":      "telegram:\n  webhook_listen: invalid\n  users:\n    - id: 1\n      role: admin\n",
		"public no users": "telegram:\n  public_url: https://bot.example.test/hook\n",
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			_, _, err := Load(writeConfig(t, content, 0o600))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestLoadRejectsBadThreadsAndRateLimits(t *testing.T) {
	tests := map[string]string{
		"zero downloads":    "threads:\n  downloads: 0\n",
		"too many uploads":  "threads:\n  uploads: 99\n",
		"too many frags":    "threads:\n  fragments: 64\n",
		"zero live":         "threads:\n  live: 0\n",
		"too many live":     "threads:\n  live: 5\n",
		"bad duration":      "rate_limit:\n  sleep_min: soon\n",
		"negative duration": "rate_limit:\n  sleep_requests: -1s\n",
		"min above max":     "rate_limit:\n  sleep_min: 30s\n  sleep_max: 5s\n",
		"bad rate":          "rate_limit:\n  download: fast\n",
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			if _, _, err := Load(writeConfig(t, content, 0o600)); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestRAMDisk(t *testing.T) {
	if Default().RAMDisk != "off" {
		t.Errorf("default ramdisk = %q", Default().RAMDisk)
	}
	for _, ok := range []string{"off", "auto", filepath.Join(t.TempDir(), "ram")} {
		if _, _, err := Load(writeConfig(t, "ramdisk: "+ok+"\n", 0o600)); err != nil {
			t.Errorf("ramdisk %q: %v", ok, err)
		}
	}
	for _, bad := range []string{"yes", "relative/dir"} {
		if _, _, err := Load(writeConfig(t, "ramdisk: "+bad+"\n", 0o600)); !errors.Is(err, ErrInvalid) {
			t.Errorf("ramdisk %q: err = %v", bad, err)
		}
	}
}

func TestResolveRAMDisk(t *testing.T) {
	exists := func(string) bool { return true }
	missing := func(string) bool { return false }
	tests := []struct {
		setting, goos string
		exists        func(string) bool
		want          string
	}{
		{"off", "linux", exists, ""},
		{"auto", "linux", exists, "/dev/shm/yt2aorg-" + strconv.Itoa(os.Getuid())},
		{"auto", "linux", missing, ""},
		{"auto", "darwin", exists, ""},
		{"auto", "windows", exists, ""},
		{"/mnt/ram", "freebsd", missing, "/mnt/ram"},
	}
	for _, tt := range tests {
		if got := ResolveRAMDisk(tt.setting, tt.goos, tt.exists); got != tt.want {
			t.Errorf("ResolveRAMDisk(%q, %q) = %q, want %q", tt.setting, tt.goos, got, tt.want)
		}
	}
}
