package cli

import (
	"context"
	"errors"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Runner archives the videos behind links as one run. *app.Archiver
// implements it.
type Runner interface {
	ArchiveMany(ctx context.Context, urls []string, opts app.Options) (app.Report, error)
}

// Deps are the outside pieces the commands need. main wires the real
// implementations; tests pass fakes.
type Deps struct {
	// Paths returns the directories for this user and platform.
	Paths func() (config.Paths, error)
	// NewRunner builds the archiving engine for cfg; upload is false for dry
	// runs (no Internet Archive keys needed); onEvent receives progress events.
	NewRunner func(ctx context.Context, cfg config.Config, paths config.Paths, upload bool, onEvent func(app.Event)) (Runner, error)
	// Checker runs `yt2aorg check`.
	Checker Checker
	// Setup and Prompt run `yt2aorg setup`.
	Setup  Setup
	Prompt Prompt
	// NewJobs opens the persistent queue for `yt2aorg jobs`.
	NewJobs func(ctx context.Context, cfg config.Config, paths config.Paths) (JobService, error)
	// NewChannels opens channel management for `yt2aorg channels`.
	NewChannels func(ctx context.Context, cfg config.Config, paths config.Paths) (ChannelService, error)
	// NewAccess opens encrypted proxy and cookie-session management.
	NewAccess func(ctx context.Context, cfg config.Config, paths config.Paths) (AccessService, error)
	// Serve runs the self-hosted dispatcher and attached interfaces until ctx
	// is cancelled or a fatal service error occurs.
	Serve func(ctx context.Context, cfg config.Config, paths config.Paths) error
	// ServerStatus performs the same readiness checks as serve and builds the
	// localized startup report without starting long-running components.
	ServerStatus func(ctx context.Context, cfg config.Config, paths config.Paths) (ServerStatus, error)
	// Lang forces the message language ("en", "hu"); "" detects it.
	Lang string
}

// ServerStatus is the structured startup/readiness report for yt2aorg serve.
type ServerStatus struct {
	Ready      bool
	Version    string
	DataDir    string
	Database   string
	Workers    int
	Checks     []CheckItem
	BotEnabled bool
	BotReason  string
	BotUsers   int
}

// errNotWired reports a command whose dependency main did not provide.
var errNotWired = errors.New("this command is not available in this build")

// CheckItem is the result of one readiness check.
type CheckItem struct {
	// Name of what was checked, e.g. "yt-dlp".
	Name string
	// OK reports whether the check passed.
	OK bool
	// Optional checks only warn when they fail.
	Optional bool
	// Detail is a version, a path or what went wrong. Never a secret.
	Detail string
	// Hint tells the user how to fix a failed check.
	Hint string
}

// Checker verifies that tools, keys and directories are ready.
type Checker interface {
	Check(ctx context.Context, paths config.Paths) ([]CheckItem, error)
}

// Setup installs tools and stores Internet Archive keys.
type Setup interface {
	// InstallTools installs or updates yt-dlp and Deno into paths.Bin.
	InstallTools(ctx context.Context, paths config.Paths, progress func(string)) error
	// EnsureSecretKey creates or validates the key used to encrypt access data.
	EnsureSecretKey(ctx context.Context, paths config.Paths) error
	// HasCredentials reports whether Internet Archive keys are configured.
	HasCredentials() bool
	// SaveCredentials writes the keys to the internetarchive ia.ini with
	// owner-only permissions and returns its path.
	SaveCredentials(ctx context.Context, access, secret string) (string, error)
}

// Prompt reads answers from the user.
type Prompt interface {
	// Line reads one line of visible input.
	Line(question string) (string, error)
	// Secret reads one line without echoing it.
	Secret(question string) (string, error)
}

// JobService is the queue subset used by the jobs command.
type JobService interface {
	// Add resolves one-video jobs and returns the persisted queue entries.
	Add(ctx context.Context, urls []string, options app.Options) ([]domain.Job, error)
	// Get returns one persisted job.
	Get(ctx context.Context, id string) (domain.Job, error)
	// List returns one filtered page of jobs.
	List(ctx context.Context, filter domain.JobFilter, page domain.JobPage) ([]domain.Job, error)
	// Retry queues a terminal or blocked job.
	Retry(ctx context.Context, id string, notBefore time.Time) error
	// Cancel prevents a job from continuing.
	Cancel(ctx context.Context, id string) error
	// Close releases the queue connection.
	Close() error
}

// ChannelService exposes watched-channel management to the CLI.
type ChannelService interface {
	Add(ctx context.Context, input app.ChannelAdd) (domain.Channel, error)
	Get(ctx context.Context, id string) (domain.Channel, error)
	List(ctx context.Context, filter domain.ChannelFilter, page domain.ChannelPage) ([]domain.Channel, error)
	Update(ctx context.Context, channel domain.Channel) error
	Pause(ctx context.Context, id string) error
	Resume(ctx context.Context, id string) error
	Remove(ctx context.Context, id string) error
	Close() error
}

// AccessService exposes encrypted proxy and cookie-session management.
type AccessService interface {
	SaveProxy(ctx context.Context, proxy domain.Proxy) error
	TestProxy(ctx context.Context, id string, userID int64) error
	ListProxies(ctx context.Context, filter domain.ProxyFilter) ([]domain.Proxy, error)
	RemoveProxy(ctx context.Context, id string, userID int64) error
	ImportSession(ctx context.Context, session domain.CookieSession, cookies []byte) (domain.CookieSession, error)
	ListSessions(ctx context.Context, filter domain.SessionFilter) ([]domain.CookieSession, error)
	RemoveSession(ctx context.Context, id string, userID int64) error
	RecoverLegacy(ctx context.Context, kind, id string, owner int64) error
	Close() error
}
