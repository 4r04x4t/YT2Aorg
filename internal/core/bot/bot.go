package bot

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// RoleAdmin can inspect all jobs and list configured users.
	RoleAdmin = "admin"
	// RoleUser can manage jobs it owns.
	RoleUser = "user"

	defaultTelegramEditInterval = time.Second
	maxTelegramDocumentBytes    = 1 << 20
	maxTelegramTextRunes        = 200
	maxTelegramMessageUTF16     = 4_096

	// stopMessageTimeout bounds the last message while the server stops.
	stopMessageTimeout = 5 * time.Second
	// maxListedLinks bounds how many jobs one reply names.
	maxListedLinks = app.MaxListedLinks
)

// User is one configured Telegram identity.
type User struct {
	ID       int64
	Role     string
	Language string
}

// URLPolicy validates one resolved web link before yt-dlp sees it.
type URLPolicy = app.LinkPolicy

// WebLink is a login link for the web interface.
type WebLink struct {
	URL string
	// Minutes is how long the link works.
	Minutes int
	// Tunnel is the command that makes the link reachable from another computer;
	// empty when the link works everywhere.
	Tunnel string
}

// ErrWebOff reports a server without a web interface.
var ErrWebOff = errors.New("the web interface is off")

// Options configures the transport-independent bot use case.
type Options struct {
	Store          ports.JobStore
	Resolver       ports.Resolver
	Client         ports.TelegramClient
	Users          []User
	Channels       *app.ChannelManager
	DefaultOptions domain.JobOptions
	// Archived finds the videos that archive.org has already.
	Archived app.ArchivedVideos
	// Logins manages the login sessions; nil switches /sessions off. Access uses
	// them for previews and tells what a job will do with a video.
	Logins *access.Sessions
	Access *access.Guard
	// Check runs the existing system readiness checks and reports them in the
	// language of the chat. Empty means /check is not configured.
	Check func(ctx context.Context, lang string) (string, error)
	// Bundle is optional; nil loads the embedded English and Hungarian
	// catalogs.
	Bundle *i18n.Bundle
	// Now and EditInterval are replaceable for progress-throttling tests.
	Now                   func() time.Time
	EditInterval          time.Duration
	MaxPendingPreviews    int
	MaxQueuedJobs         int
	MaxEntriesPerLink     int
	MaxConcurrentResolves int
	ResolveTimeout        time.Duration
	PreviewTTL            time.Duration
	URLPolicy             URLPolicy
	// Intake is shared with the web interface, so that both stay within the
	// limits together. nil makes one from the options above.
	Intake *app.Intake
	// WebLink creates a login link for the web interface. nil or ErrWebOff means
	// that there is none.
	WebLink func(ctx context.Context, userID int64) (WebLink, error)
	// Routes shows and tests the routes to video sites; nil shows none.
	Routes *app.RouteDesk
	// Pauses is optional; without it, replies do not mention paused sites.
	Pauses PauseLister
	// Uploads is optional; without it, replies do not mention a hold of the uploads.
	Uploads UploadHoldView
	// ServerCommand returns the command that solves the problem of a job on the server,
	// or "". The names of the problems are those of app.ProblemKeys. nil knows none.
	ServerCommand func(job domain.Job, problem string) string
}

// Bot handles updates, commands and callbacks, and implements
// ports.Notifier for one edited progress message per job.
type Bot struct {
	repair   func(job domain.Job, problem string) string
	store    ports.JobStore
	client   ports.TelegramClient
	check    func(ctx context.Context, lang string) (string, error)
	bundle   *i18n.Bundle
	users    map[int64]User
	intake   *app.Intake
	jobs     *app.JobDesk
	channels *app.ChannelDesk
	logins   *access.Sessions
	webLink  func(context.Context, int64) (WebLink, error)
	pauses   PauseLister
	uploads  UploadHoldView
	routes   *app.RouteDesk
	// listingNotice is how long a channel may be read before the chat is told.
	listingNotice time.Duration

	Now          func() time.Time
	EditInterval time.Duration

	mu        sync.Mutex
	languages map[int64]string
	// messages holds the message that shows each open preview, by token.
	messages map[string]int64
	awaiting map[string]string
	lastEdit map[string]time.Time

	pauseMu       sync.Mutex
	pauseMessages map[string]pauseMessage // by pauseKey
}

// New validates and constructs a Telegram bot use case.
func New(options Options) (*Bot, error) {
	if options.Store == nil || options.Resolver == nil || options.Client == nil {
		return nil, errors.New("telegram bot needs a store, resolver and client")
	}
	users, err := configuredUsers(options.Users)
	if err != nil {
		return nil, err
	}
	bundle := options.Bundle
	if bundle == nil {
		loaded, err := i18n.Load()
		if err != nil {
			return nil, err
		}
		bundle = loaded
	}
	interval := options.EditInterval
	if interval <= 0 {
		interval = defaultTelegramEditInterval
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	bot := &Bot{
		store:        options.Store,
		client:       options.Client,
		check:        options.Check,
		bundle:       bundle,
		users:        users,
		intake:       options.Intake,
		repair:       options.ServerCommand,
		logins:       options.Logins,
		webLink:      options.WebLink,
		pauses:       options.Pauses,
		uploads:      options.Uploads,
		routes:       options.Routes,
		Now:          now,
		EditInterval: interval,
		languages:    make(map[int64]string),
		messages:     make(map[string]int64),
		awaiting:     make(map[string]string),
		lastEdit:     make(map[string]time.Time),

		listingNotice: defaultListingNotice,
		pauseMessages: make(map[string]pauseMessage),
	}
	if bot.routes == nil {
		bot.routes = &app.RouteDesk{}
	}
	if bot.intake == nil {
		bot.intake = newIntake(options, func() time.Time { return bot.Now() })
	}
	bot.jobs = &app.JobDesk{Store: options.Store, Intake: bot.intake}
	if options.Channels != nil {
		bot.channels = &app.ChannelDesk{Manager: options.Channels, Intake: bot.intake}
	}
	return bot, nil
}

// configuredUsers checks the allowlist and returns it by user ID.
func configuredUsers(configured []User) (map[int64]User, error) {
	users := make(map[int64]User, len(configured))
	admins := 0
	for _, user := range configured {
		switch {
		case user.ID <= 0:
			return nil, fmt.Errorf("telegram user ID %d must be positive", user.ID)
		case user.Role != RoleAdmin && user.Role != RoleUser:
			return nil, fmt.Errorf("telegram user %d has invalid role %q", user.ID, user.Role)
		}
		if _, duplicate := users[user.ID]; duplicate {
			return nil, fmt.Errorf("telegram user %d is configured twice", user.ID)
		}
		users[user.ID] = user
		if user.Role == RoleAdmin {
			admins++
		}
	}
	if admins == 0 {
		return nil, errors.New("telegram needs at least one admin")
	}
	return users, nil
}

func newIntake(options Options, now func() time.Time) *app.Intake {
	intake := &app.Intake{
		Store:    options.Store,
		Resolver: options.Resolver,
		Archived: options.Archived,
		Access:   options.Access,
		Policy:   options.URLPolicy,
		Defaults: options.DefaultOptions,
		Limits: app.IntakeLimits{
			Previews:       options.MaxPendingPreviews,
			QueuedJobs:     options.MaxQueuedJobs,
			EntriesPerLink: options.MaxEntriesPerLink,
			Lookups:        options.MaxConcurrentResolves,
			LookupTimeout:  options.ResolveTimeout,
			PreviewTTL:     options.PreviewTTL,
		},
		Now: now,
	}
	if options.Channels != nil {
		intake.Listings = options.Channels
	}
	return intake
}

// actor is the person behind a configured user.
func (u User) actor() app.Actor {
	actor, err := app.NewActor(u.ID, u.Role == RoleAdmin)
	if err != nil {
		return app.Actor{} // may do nothing; New refuses such users
	}
	return actor
}
