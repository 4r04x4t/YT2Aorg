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
)

var (
	errTelegramEntriesLimit = errors.New("telegram link has too many entries")
	errTelegramQueueLimit   = errors.New("telegram user queue limit reached")
)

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
	// PreviewFetch supplies ephemeral, user-scoped credentials for link previews.
	PreviewFetch func(context.Context, int64, string, domain.FetchOptions) (domain.FetchOptions, error)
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
	previewFetch   func(context.Context, int64, string, domain.FetchOptions) (domain.FetchOptions, error)

	Now          func() time.Time
	EditInterval time.Duration

	mu           sync.Mutex
	queueMu      sync.Mutex
	languages    map[int64]string
	previews     map[string]*telegramPreview
	reservations map[int64]int
	awaiting     map[string]string
	lastEdit     map[string]time.Time
}

type telegramPreview struct {
	Token      string
	UserID     int64
	ChatID     int64
	MessageID  int64
	SourceURL  string
	Entries    []ports.Entry
	Options    domain.JobOptions
	Title      string
	Site       string
	Duration   time.Duration
	Size       int64
	VideoCount int
	Language   string
	CreatedAt  time.Time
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
		previewFetch:   options.PreviewFetch,
		Now:            now,
		EditInterval:   interval,
		languages:      make(map[int64]string),
		previews:       make(map[string]*telegramPreview),
		reservations:   make(map[int64]int),
		awaiting:       make(map[string]string),
		lastEdit:       make(map[string]time.Time),
	}, nil
}

// Handle processes one transport-neutral Telegram update. Unlisted users get
// no response and no queue access.
