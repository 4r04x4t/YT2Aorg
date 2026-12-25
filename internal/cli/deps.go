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
	// NewQueueRun opens the queue for `yt2aorg jobs run`.
	NewQueueRun func(ctx context.Context, cfg config.Config, paths config.Paths, options QueueRunOptions) (QueueRunner, error)
	// RestoreQueue lets the queue of this computer go on with the newest copy in a
	// directory.
	RestoreQueue func(ctx context.Context, cfg config.Config, paths config.Paths, options RestoreOptions) (Restored, error)
	// NewChannels opens channel management for `yt2aorg channels`.
	NewChannels func(ctx context.Context, cfg config.Config, paths config.Paths) (ChannelService, error)
	// NewAccess opens login sessions, the choices for members-only videos and the
	// private folder.
	NewAccess AccessFactory
	// NewRoutes opens the routes to video sites.
	NewRoutes func(ctx context.Context, cfg config.Config, paths config.Paths) (*Routes, error)
	// Serve runs the self-hosted dispatcher and attached interfaces until ctx
	// is cancelled or a fatal service error occurs.
	Serve func(ctx context.Context, cfg config.Config, paths config.Paths) error
	// ServerStatus performs the same readiness checks as serve and builds the
	// localized startup report without starting long-running components.
	ServerStatus func(ctx context.Context, cfg config.Config, paths config.Paths) (ServerStatus, error)
	// WebLogin creates a login link for the web interface of the running server.
	// The error is a *WebLoginProblem when the user can do something about it.
	WebLogin func(ctx context.Context, cfg config.Config, paths config.Paths) (WebLink, error)
	// ServiceCommand returns the command line that runs yt2aorg with args for an
	// installed service, when paths belong to somebody else; otherwise "".
	ServiceCommand func(paths config.Paths, args ...string) string
	// Care looks after the data of a server for `yt2aorg server`.
	Care ServerCare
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
	// JobsCommand and ChannelsCommand add a job or a channel to this server.
	JobsCommand, ChannelsCommand string
	// WebEnabled reports that the web interface will start. Then the server
	// starts also when Ready is false, and waits for its setup.
	WebEnabled bool
	// WebReason names why there is no web interface, WebDir its directory.
	WebReason string
	WebDir    string
	// WebURL is its address, WebLogin the command that prints a login link.
	WebURL   string
	WebLogin string
	// WebTunnel is the command that reaches it from another computer; empty when
	// the address works there. WebTunnelHost reports that the user has to put the
	// server into it.
	WebTunnel     string
	WebTunnelHost bool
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
	// DetailKey and HintKey name messages that are shown instead of Detail and
	// Hint in the user's language; Args are their placeholder names and values.
	DetailKey, HintKey string
	Args               []string
	// Free is the free space of a folder in bytes.
	Free int64
}

// Checker verifies that tools, keys and directories are ready.
type Checker interface {
	Check(ctx context.Context, paths config.Paths) ([]CheckItem, error)
}

// Setup installs tools and stores Internet Archive keys.
type Setup interface {
	// InstallTools installs or updates yt-dlp and Deno into paths.Bin.
	InstallTools(ctx context.Context, paths config.Paths, progress func(string)) error
	// HasCredentials reports whether Internet Archive keys are configured.
	HasCredentials() bool
	// SaveCredentials writes the keys to the internetarchive ia.ini with
	// owner-only permissions and returns its path.
	SaveCredentials(ctx context.Context, access, secret string) (string, error)
}

// Prompt reads answers from the user. Both methods return at once when ctx is
// cancelled, which is what Ctrl+C does.
type Prompt interface {
	// Line reads one line of visible input.
	Line(ctx context.Context, question string) (string, error)
	// Secret reads one line without echoing it.
	Secret(ctx context.Context, question string) (string, error)
}

// JobService is the queue subset used by the jobs command.
type JobService interface {
	// Add resolves one-video jobs and returns the persisted queue entries.
	Add(ctx context.Context, urls []string, options app.Options) ([]domain.Job, error)
	// Get returns one persisted job.
	Get(ctx context.Context, id string) (domain.Job, error)
	// List returns one filtered page of jobs.
	List(ctx context.Context, filter domain.JobFilter, page domain.JobPage) ([]domain.Job, error)
	// SitePauses returns the sites whose jobs wait after a bot check.
	SitePauses(ctx context.Context) ([]domain.SitePause, error)
	// Retry queues a terminal or blocked job, or one that waits for the data cap.
	Retry(ctx context.Context, id string, notBefore time.Time) error
	// RetryOwnItem is Retry for a job that is blocked by an existing item which
	// the user declares their own. domain.ErrNoOwnershipQuestion reports a job
	// that is not blocked by this item for that reason.
	RetryOwnItem(ctx context.Context, id, identifier string, notBefore time.Time) error
	// ChangeCollection gives jobs that archive.org holds nothing of another collection.
	ChangeCollection(ctx context.Context, change domain.CollectionChange) (int, error)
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
	// VideoStates counts the videos of a channel that wait or cannot be archived.
	VideoStates(ctx context.Context, id string) (app.ChannelVideoStates, error)
	// SitePauses returns the sites that are not checked after a bot check.
	SitePauses(ctx context.Context) ([]domain.SitePause, error)
	Close() error
}
