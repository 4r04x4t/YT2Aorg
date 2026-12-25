package config

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ErrInvalid reports an invalid configuration value.
var ErrInvalid = errors.New("invalid configuration")

// Period is the length of a data-cap period.
type Period string

// Data-cap periods.
const (
	PeriodDay   Period = "day"
	PeriodMonth Period = "month"
)

// DataCap limits the bytes downloaded plus uploaded per period. Limit 0 means
// no cap.
type DataCap struct {
	Limit  ByteSize `yaml:"limit"`
	Period Period   `yaml:"period"`
}

// Threads sets how much work runs at the same time.
type Threads struct {
	// Downloads is the number of videos downloaded in parallel (1–16).
	Downloads int `yaml:"downloads"`
	// Uploads is the number of uploads in parallel (1–8).
	Uploads int `yaml:"uploads"`
	// Fragments is yt-dlp's concurrent fragment downloads per video (1–32).
	Fragments int `yaml:"fragments"`
	// Live is the number of live streams the server records in parallel (1–4),
	// in addition to Downloads.
	Live int `yaml:"live"`
}

// Log configures structured server logging.
type Log struct {
	// Level is one of debug, info, warn or error.
	Level string `yaml:"level"`
	// Format is text or json.
	Format string `yaml:"format"`
}

// RateLimit slows traffic down to stay polite and avoid bot checks.
type RateLimit struct {
	// Download caps download speed in bytes per second (0 = unlimited).
	Download ByteSize `yaml:"download"`
	// Upload caps upload speed in bytes per second (0 = unlimited).
	Upload ByteSize `yaml:"upload"`
	// SleepRequests is the pause between metadata requests to a site.
	SleepRequests Duration `yaml:"sleep_requests"`
	// SleepMin and SleepMax bound the random pause between two videos.
	SleepMin Duration `yaml:"sleep_min"`
	SleepMax Duration `yaml:"sleep_max"`
	// Sites replaces SleepMin and SleepMax for the queued videos of single
	// sites, by domain, such as twitch.tv.
	Sites map[string]SitePause `yaml:"sites"`
}

// Server configures the persistent queue and local dispatcher pool.
type Server struct {
	// Database is the SQLite file. Relative paths are resolved below the data
	// directory; empty selects jobs.sqlite there.
	Database string `yaml:"database"`
	// Lease is how long a worker owns a job without a heartbeat.
	Lease Duration `yaml:"lease"`
	// Heartbeat renews an active lease.
	Heartbeat Duration `yaml:"heartbeat"`
	// Poll is the pause when no job is runnable.
	Poll Duration `yaml:"poll"`
	// BackoffBase is the first retry delay.
	BackoffBase Duration `yaml:"backoff_base"`
	// BackoffMax caps exponential retry delay before jitter.
	BackoffMax Duration `yaml:"backoff_max"`
	// MaxAttempts is the maximum number of leases before a normal failure
	// becomes terminal.
	MaxAttempts int `yaml:"max_attempts"`
	// Retention deletes terminal jobs older than this duration. Zero keeps them.
	Retention Duration `yaml:"retention"`
}

// TelegramUser is one allowlisted Telegram identity.
type TelegramUser struct {
	ID       int64  `yaml:"id"`
	Role     string `yaml:"role"`
	Language string `yaml:"language"`
}

// Telegram configures the optional bot transport and allowlist.
type Telegram struct {
	// TokenFile holds the bot token when it is not in
	// YT2AORG_TELEGRAM_TOKEN. Relative paths are below the config directory.
	TokenFile string `yaml:"token_file"`
	// PublicURL enables webhook mode. Empty uses long polling.
	PublicURL string `yaml:"public_url"`
	// WebhookListen is the local HTTP address served behind a reverse proxy.
	WebhookListen string `yaml:"webhook_listen"`
	// AllowGenericURLs permits public generic sites for regular bot users.
	AllowGenericURLs bool `yaml:"allow_generic_urls"`
	// MaxPendingPreviews bounds unresolved and active previews per user.
	MaxPendingPreviews int `yaml:"max_pending_previews"`
	// MaxQueuedJobs bounds active jobs submitted by each bot user.
	MaxQueuedJobs int `yaml:"max_queued_jobs"`
	// MaxEntriesPerLink bounds expanded playlist or channel entries.
	MaxEntriesPerLink int `yaml:"max_entries_per_link"`
	// MaxConcurrentResolves bounds expensive resolver processes.
	MaxConcurrentResolves int `yaml:"max_concurrent_resolves"`
	// ResolveTimeout bounds one preview lookup.
	ResolveTimeout Duration `yaml:"resolve_timeout"`
	// PreviewTTL expires inactive callback state.
	PreviewTTL Duration `yaml:"preview_ttl"`
	// Users is the complete allowlist; at least one admin is required.
	Users []TelegramUser `yaml:"users"`
}

// Config is the content of config.yaml. Every field is optional.
type Config struct {
	// Collection is the default Internet Archive collection.
	Collection string `yaml:"collection"`
	// WorkDir overrides the work directory.
	WorkDir string `yaml:"work_dir"`
	// Reserve is free space that must remain after a download.
	Reserve ByteSize `yaml:"reserve"`
	// MaxWork is the storage cap: the largest download allowed (0 = none).
	MaxWork ByteSize `yaml:"max_work"`
	DataCap DataCap  `yaml:"data_cap"`
	// Threads sets parallelism.
	Threads Threads `yaml:"threads"`
	// RateLimit sets speed limits and pauses.
	RateLimit RateLimit `yaml:"rate_limit"`
	// Proxy is an http, https, socks5 or socks5h proxy URL.
	Proxy string `yaml:"proxy"`
	// Routes configure several ways to video sites, with an order.
	Routes Routes `yaml:"routes"`
	// Cookies is a Netscape cookies.txt file.
	Cookies string `yaml:"cookies"`
	// Streams is "mux" (default) or "separate".
	Streams string `yaml:"streams"`
	// Comments is "off" (default), "top" or "all": which comments are archived
	// with a video.
	Comments string `yaml:"comments"`
	// CommentsLimit is the most comments per video; 0 takes the default of the
	// mode.
	CommentsLimit int `yaml:"comments_limit"`
	// CommentsMaxSize is the most bytes that comments may add to an info.json; 0
	// takes the default.
	CommentsMaxSize ByteSize `yaml:"comments_max_size"`
	// Chat is "off" (default), "messages" or "messages+avatars": how much of the
	// chat of a stream is archived, live or as a replay.
	Chat string `yaml:"chat"`
	// ExtrasTimeout is how long fetching the comments, the chat replay or its
	// pictures may take for one video.
	ExtrasTimeout Duration `yaml:"extras_timeout"`
	// IncludeMembersOnly allows direct CLI archives of members-only videos.
	// Queued jobs never publish them.
	IncludeMembersOnly bool `yaml:"include_members_only"`
	// RAMDisk is "off" (default), "auto" (Linux /dev/shm) or an absolute path
	// of a RAM-backed directory used for videos that fit in it.
	RAMDisk string `yaml:"ramdisk"`
	// Twitch configures what is special about Twitch.
	Twitch Twitch `yaml:"twitch"`
	// Server configures `yt2aorg serve` and the jobs ledger.
	Server Server `yaml:"server"`
	// Telegram configures the optional self-hosted bot.
	Telegram Telegram `yaml:"telegram"`
	// Web configures the web interface.
	Web Web `yaml:"web"`
	// Log configures structured server logging.
	Log Log `yaml:"log"`
}

// Default returns the configuration used when no file exists.
func Default() Config {
	return Config{
		Reserve:  1_000_000_000,
		DataCap:  DataCap{Period: PeriodMonth},
		Streams:  "mux",
		RAMDisk:  "off",
		Twitch:   Twitch{Live: TwitchPastBroadcast},
		Comments: string(domain.CommentsOff), CommentsMaxSize: ByteSize(domain.DefaultCommentBytes),
		Chat: string(domain.ChatOff), ExtrasTimeout: defaultExtrasTimeout,
		Threads: Threads{Downloads: 1, Uploads: 1, Fragments: 1, Live: 1},
		RateLimit: RateLimit{
			SleepRequests: Duration(1e9),
			SleepMin:      Duration(5e9),
			SleepMax:      Duration(15e9),
		},
		Server: Server{
			Lease:       Duration(2 * 60e9),
			Heartbeat:   Duration(30e9),
			Poll:        Duration(1e9),
			BackoffBase: Duration(30e9),
			BackoffMax:  Duration(30 * 60e9),
			MaxAttempts: 5,
			Retention:   Duration(30 * 24 * 60 * 60e9),
		},
		Routes: defaultRoutes(),
		Web:    defaultWeb(),
		Log:    Log{Level: "info", Format: "text"},
		Telegram: Telegram{
			WebhookListen:         "127.0.0.1:8090",
			MaxPendingPreviews:    5,
			MaxQueuedJobs:         100,
			MaxEntriesPerLink:     50,
			MaxConcurrentResolves: 2,
			ResolveTimeout:        Duration(30 * 1e9),
			PreviewTTL:            Duration(15 * 60 * 1e9),
		},
	}
}

// Load reads the YAML file at path on top of Default. A missing file is not
// an error. warning is non-empty when the file holds credentials but other
// users can read it.
func Load(path string) (cfg Config, warning string, err error) {
	cfg = Default()
	data, err := os.ReadFile(path) // #nosec G304 -- the path is the user's own config file
	if errors.Is(err, os.ErrNotExist) {
		return cfg, "", nil
	}
	if err != nil {
		return Config{}, "", fmt.Errorf("read %s: %w", path, err)
	}
	if err := decode(data, &cfg); err != nil {
		return Config{}, "", fmt.Errorf("%w: %s: %v", ErrInvalid, path, err)
	}
	cfg.expandHome()
	if err := cfg.Validate(); err != nil {
		return Config{}, "", fmt.Errorf("%s: %w", path, err)
	}
	return cfg, permissionWarning(path, cfg), nil
}

var collectionPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]*$`)

// Validate checks every field.
func (c Config) Validate() error {
	if !collectionPattern.MatchString(c.Collection) {
		return fmt.Errorf("%w: collection %q must be an archive.org identifier", ErrInvalid, c.Collection)
	}
	if c.DataCap.Period != PeriodDay && c.DataCap.Period != PeriodMonth {
		return fmt.Errorf("%w: data_cap.period must be day or month", ErrInvalid)
	}
	if c.Streams != "mux" && c.Streams != "separate" {
		return fmt.Errorf("%w: streams must be mux or separate", ErrInvalid)
	}
	if c.RAMDisk != "off" && c.RAMDisk != "auto" && !filepath.IsAbs(c.RAMDisk) {
		return fmt.Errorf("%w: ramdisk must be off, auto or an absolute path", ErrInvalid)
	}
	return cmp.Or(
		c.validateExtras(), c.Twitch.validate(), c.RateLimit.validate(), c.Threads.validate(), c.Server.validate(),
		c.Telegram.validate(), c.Web.validate(), c.Log.validate(), validateProxy(c.Proxy), c.validateRoutes(),
	)
}

func (l Log) validate() error {
	switch l.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("%w: log.level must be debug, info, warn or error", ErrInvalid)
	}
	switch l.Format {
	case "text", "json":
	default:
		return fmt.Errorf("%w: log.format must be text or json", ErrInvalid)
	}
	return nil
}

func (s Server) validate() error {
	switch {
	case s.Lease <= 0:
		return fmt.Errorf("%w: server.lease must be positive", ErrInvalid)
	case s.Heartbeat <= 0 || s.Heartbeat >= s.Lease:
		return fmt.Errorf("%w: server.heartbeat must be positive and shorter than server.lease", ErrInvalid)
	case s.Poll <= 0:
		return fmt.Errorf("%w: server.poll must be positive", ErrInvalid)
	case s.BackoffBase <= 0:
		return fmt.Errorf("%w: server.backoff_base must be positive", ErrInvalid)
	case s.BackoffMax < s.BackoffBase:
		return fmt.Errorf("%w: server.backoff_max must be at least server.backoff_base", ErrInvalid)
	case s.MaxAttempts < 1 || s.MaxAttempts > 100:
		return fmt.Errorf("%w: server.max_attempts must be 1-100", ErrInvalid)
	case s.Retention < 0:
		return fmt.Errorf("%w: server.retention must not be negative", ErrInvalid)
	}
	return nil
}

func (t Telegram) validate() error {
	if err := validateTelegramListen(t.WebhookListen); err != nil {
		return err
	}
	if err := validateTelegramPublicURL(t.PublicURL, len(t.Users)); err != nil {
		return err
	}
	switch {
	case t.MaxPendingPreviews <= 0:
		return fmt.Errorf("%w: telegram.max_pending_previews must be positive", ErrInvalid)
	case t.MaxQueuedJobs <= 0:
		return fmt.Errorf("%w: telegram.max_queued_jobs must be positive", ErrInvalid)
	case t.MaxEntriesPerLink <= 0:
		return fmt.Errorf("%w: telegram.max_entries_per_link must be positive", ErrInvalid)
	case t.MaxConcurrentResolves <= 0:
		return fmt.Errorf("%w: telegram.max_concurrent_resolves must be positive", ErrInvalid)
	case t.ResolveTimeout <= 0:
		return fmt.Errorf("%w: telegram.resolve_timeout must be positive", ErrInvalid)
	case t.PreviewTTL <= 0:
		return fmt.Errorf("%w: telegram.preview_ttl must be positive", ErrInvalid)
	}
	return validateTelegramUsers(t.Users)
}

func validateTelegramListen(raw string) error {
	if _, _, err := net.SplitHostPort(raw); err != nil {
		return fmt.Errorf("%w: telegram.webhook_listen must be host:port", ErrInvalid)
	}
	_, port, _ := net.SplitHostPort(raw)
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("%w: telegram.webhook_listen port must be 1-65535", ErrInvalid)
	}
	return nil
}

func validateTelegramPublicURL(raw string, users int) error {
	if raw != "" {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return fmt.Errorf("%w: telegram.public_url must be an https URL without credentials", ErrInvalid)
		}
		if users == 0 {
			return fmt.Errorf("%w: telegram.public_url requires an allowlist", ErrInvalid)
		}
	}
	return nil
}

func validateTelegramUsers(users []TelegramUser) error {
	seen := make(map[int64]bool, len(users))
	admins := 0
	for _, user := range users {
		if user.ID <= 0 {
			return fmt.Errorf("%w: telegram user IDs must be positive", ErrInvalid)
		}
		if seen[user.ID] {
			return fmt.Errorf("%w: telegram user %d appears twice", ErrInvalid, user.ID)
		}
		seen[user.ID] = true
		switch user.Role {
		case "admin":
			admins++
		case "user":
		default:
			return fmt.Errorf("%w: telegram user %d role must be admin or user", ErrInvalid, user.ID)
		}
		if user.Language != "" && user.Language != "en" && user.Language != "hu" {
			return fmt.Errorf("%w: telegram user %d language must be en or hu", ErrInvalid, user.ID)
		}
	}
	if len(users) > 0 && admins == 0 {
		return fmt.Errorf("%w: telegram allowlist needs an admin", ErrInvalid)
	}
	return nil
}

// validate checks the thread counts.
func (t Threads) validate() error {
	switch {
	case t.Downloads < 1 || t.Downloads > 16:
		return fmt.Errorf("%w: threads.downloads must be 1-16", ErrInvalid)
	case t.Uploads < 1 || t.Uploads > 8:
		return fmt.Errorf("%w: threads.uploads must be 1-8", ErrInvalid)
	case t.Fragments < 1 || t.Fragments > 32:
		return fmt.Errorf("%w: threads.fragments must be 1-32", ErrInvalid)
	case t.Live < 1 || t.Live > 4:
		return fmt.Errorf("%w: threads.live must be 1-4", ErrInvalid)
	}
	return nil
}

// validateProxy accepts "" or an http, https, socks5 or socks5h URL with a host.
func validateProxy(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: proxy %s is not a URL with a host", ErrInvalid, RedactURL(raw))
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
		return nil
	}
	return fmt.Errorf("%w: proxy %s must use http, https, socks5 or socks5h", ErrInvalid, RedactURL(raw))
}

// permissionWarning warns when a file with credentials is readable by others.
func permissionWarning(path string, c Config) string {
	if runtime.GOOS == "windows" || !hasPassword(c.Proxy) {
		return ""
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm()&0o077 == 0 {
		return ""
	}
	return fmt.Sprintf("%s contains a proxy password and is readable by other users; run: chmod 600 %s", path, path)
}

// hasPassword reports whether raw is a URL with a password.
func hasPassword(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return false
	}
	_, ok := u.User.Password()
	return ok
}

// RedactURL hides the password of a URL; unparsable input is hidden entirely.
func RedactURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "****"
	}
	// url.Redacted writes "xxxxx" for the password; use the project's "****".
	return strings.Replace(u.Redacted(), ":xxxxx@", ":****@", 1)
}

// ResolveRAMDisk turns the ramdisk setting into a directory, or "" for none.
// "auto" means /dev/shm/yt2aorg-<uid> on Linux when /dev/shm exists (one
// private directory per user); other systems have no RAM-backed directory by
// default.
func ResolveRAMDisk(setting, goos string, exists func(string) bool) string {
	switch setting {
	case "off", "":
		return ""
	case "auto":
		if goos == "linux" && exists("/dev/shm") {
			return "/dev/shm/" + appName + "-" + strconv.Itoa(os.Getuid())
		}
		return ""
	}
	return setting
}
