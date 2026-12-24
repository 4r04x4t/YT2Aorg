package bot

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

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
	maxTelegramLinks            = 50
	maxTelegramTextRunes        = 200
	maxTelegramMessageUTF16     = 4_096
	defaultPendingPreviews      = 5
	defaultQueuedJobs           = 100
	defaultEntriesPerLink       = 50
	defaultConcurrentResolves   = 2
	defaultResolveTimeout       = 30 * time.Second
	defaultPreviewTTL           = 15 * time.Minute

	// listTimeoutLinks bounds the time one list may take to check: as long as
	// this many links that each use their whole lookup timeout.
	listTimeoutLinks = 20
	// stopMessageTimeout bounds the last message while the server stops.
	stopMessageTimeout = 5 * time.Second
	// maxListedLinks bounds how many links or jobs one reply names.
	maxListedLinks = 20
	// jobPageSize is one page when a user's unfinished jobs are counted.
	jobPageSize = 100
	// streamLeadTime is how long before its scheduled start a stream job runs.
	streamLeadTime = 2 * time.Minute
)

var errTelegramEntriesLimit = errors.New("telegram link has too many entries")

// User is one configured Telegram identity.
type User struct {
	ID       int64
	Role     string
	Language string
}

// URLPolicy validates one resolved web link before yt-dlp sees it.
type URLPolicy interface {
	Validate(context.Context, string, bool) error
}

// Options configures the transport-independent bot use case.
type Options struct {
	Store          ports.JobStore
	Resolver       ports.Resolver
	Client         ports.TelegramClient
	Users          []User
	Channels       *app.ChannelManager
	DefaultOptions domain.JobOptions
	// Check runs the existing system readiness checks. Empty means /check is
	// not configured.
	Check func(context.Context) (string, error)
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
}

// Bot handles updates, commands and callbacks, and implements
// ports.Notifier for one edited progress message per job.
type Bot struct {
	store          ports.JobStore
	resolver       ports.Resolver
	client         ports.TelegramClient
	check          func(context.Context) (string, error)
	bundle         *i18n.Bundle
	defaultOptions domain.JobOptions
	users          map[int64]User
	channels       *app.ChannelManager
	maxPreviews    int
	maxQueued      int
	maxEntries     int
	resolveTimeout time.Duration
	previewTTL     time.Duration
	resolveSlots   chan struct{}
	urlPolicy      URLPolicy

	Now          func() time.Time
	EditInterval time.Duration

	mu        sync.Mutex
	queueMu   sync.Mutex
	languages map[int64]string
	previews  map[string]*telegramPreview
	// finished holds the tokens of previews that were archived or cancelled, so
	// that a second tap does not replace the result with "expired".
	finished     map[string]time.Time
	reservations map[int64]int
	awaiting     map[string]string
	lastEdit     map[string]time.Time
}

type telegramPreview struct {
	Token     string
	UserID    int64
	ChatID    int64
	MessageID int64
	SourceURL string
	Entries   []ports.Entry
	// Videos holds what the site said about the entries that were looked up, by
	// URL. Of a playlist or channel that is only the first one.
	Videos map[string]videoState
	// Links and LinksAccepted describe a preview of a whole list; both are zero
	// for the preview of one link.
	Links         int
	LinksAccepted int
	// Archiving marks a preview whose Archive button is being handled.
	Archiving  bool
	Options    domain.JobOptions
	Title      string
	Site       string
	Duration   time.Duration
	Size       int64
	VideoCount int
	Language   string
	CreatedAt  time.Time
}

// videoState is what a lookup told about one entry.
type videoState struct {
	Kind domain.JobKind
	// Upcoming marks a stream that has not begun. StartsAt is its scheduled
	// start, or zero when the site does not tell.
	Upcoming bool
	StartsAt time.Time
	// JustEnded marks a stream whose final video the site is still preparing.
	JustEnded bool
	// Extras is what will be archived next to the video.
	Extras app.ExtrasPlan
	// Warning is the message key that tells why the video will not be published
	// although it can be looked up; empty for a public video.
	Warning string
}

// New validates and constructs a Telegram bot use case.
func New(options Options) (*Bot, error) {
	if options.Store == nil || options.Resolver == nil || options.Client == nil {
		return nil, errors.New("telegram bot needs a store, resolver and client")
	}
	users := make(map[int64]User, len(options.Users))
	admins := 0
	for _, user := range options.Users {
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
	maxPreviews := positiveOrDefault(options.MaxPendingPreviews, defaultPendingPreviews)
	maxQueued := positiveOrDefault(options.MaxQueuedJobs, defaultQueuedJobs)
	maxEntries := positiveOrDefault(options.MaxEntriesPerLink, defaultEntriesPerLink)
	maxResolves := positiveOrDefault(options.MaxConcurrentResolves, defaultConcurrentResolves)
	resolveTimeout := positiveDurationOrDefault(options.ResolveTimeout, defaultResolveTimeout)
	previewTTL := positiveDurationOrDefault(options.PreviewTTL, defaultPreviewTTL)
	return &Bot{
		store:          options.Store,
		resolver:       options.Resolver,
		client:         options.Client,
		check:          options.Check,
		bundle:         bundle,
		defaultOptions: cloneJobOptions(options.DefaultOptions),
		users:          users,
		channels:       options.Channels,
		maxPreviews:    maxPreviews,
		maxQueued:      maxQueued,
		maxEntries:     maxEntries,
		resolveTimeout: resolveTimeout,
		previewTTL:     previewTTL,
		resolveSlots:   make(chan struct{}, maxResolves),
		urlPolicy:      options.URLPolicy,
		Now:            now,
		EditInterval:   interval,
		languages:      make(map[int64]string),
		previews:       make(map[string]*telegramPreview),
		finished:       make(map[string]time.Time),
		reservations:   make(map[int64]int),
		awaiting:       make(map[string]string),
		lastEdit:       make(map[string]time.Time),
	}, nil
}
