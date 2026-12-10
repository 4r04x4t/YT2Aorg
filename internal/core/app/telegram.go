package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// TelegramRoleAdmin can inspect all jobs and list configured users.
	TelegramRoleAdmin = "admin"
	// TelegramRoleUser can manage jobs it owns.
	TelegramRoleUser = "user"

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

// TelegramUser is one configured Telegram identity.
type TelegramUser struct {
	ID       int64
	Role     string
	Language string
}

// TelegramURLPolicy validates one resolved web link before yt-dlp sees it.
type TelegramURLPolicy interface {
	Validate(context.Context, string, bool) error
}

// TelegramBotOptions configures the transport-independent bot use case.
type TelegramBotOptions struct {
	Store          ports.JobStore
	Resolver       ports.Resolver
	Client         ports.TelegramClient
	Users          []TelegramUser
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
	URLPolicy             TelegramURLPolicy
}

// TelegramBot handles updates, commands and callbacks, and implements
// ports.Notifier for one edited progress message per job.
type TelegramBot struct {
	store          ports.JobStore
	resolver       ports.Resolver
	client         ports.TelegramClient
	check          func(context.Context) (string, error)
	bundle         *i18n.Bundle
	defaultOptions domain.JobOptions
	users          map[int64]TelegramUser
	maxPreviews    int
	maxQueued      int
	maxEntries     int
	resolveTimeout time.Duration
	previewTTL     time.Duration
	resolveSlots   chan struct{}
	urlPolicy      TelegramURLPolicy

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

// NewTelegramBot validates and constructs a Telegram bot use case.
func NewTelegramBot(options TelegramBotOptions) (*TelegramBot, error) {
	if options.Store == nil || options.Resolver == nil || options.Client == nil {
		return nil, errors.New("telegram bot needs a store, resolver and client")
	}
	users := make(map[int64]TelegramUser, len(options.Users))
	admins := 0
	for _, user := range options.Users {
		switch {
		case user.ID <= 0:
			return nil, fmt.Errorf("telegram user ID %d must be positive", user.ID)
		case user.Role != TelegramRoleAdmin && user.Role != TelegramRoleUser:
			return nil, fmt.Errorf("telegram user %d has invalid role %q", user.ID, user.Role)
		}
		if _, duplicate := users[user.ID]; duplicate {
			return nil, fmt.Errorf("telegram user %d is configured twice", user.ID)
		}
		users[user.ID] = user
		if user.Role == TelegramRoleAdmin {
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
	return &TelegramBot{
		store:          options.Store,
		resolver:       options.Resolver,
		client:         options.Client,
		check:          options.Check,
		bundle:         bundle,
		defaultOptions: cloneJobOptions(options.DefaultOptions),
		users:          users,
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
		reservations:   make(map[int64]int),
		awaiting:       make(map[string]string),
		lastEdit:       make(map[string]time.Time),
	}, nil
}

// Handle processes one transport-neutral Telegram update. Unlisted users get
// no response and no queue access.
func (b *TelegramBot) Handle(ctx context.Context, update ports.TelegramUpdate) error {
	b.prunePreviews()
	user, allowed := b.user(update.UserID)
	if !allowed {
		return nil
	}
	lang := b.language(user, update.LanguageCode)
	var err error
	if update.CallbackData != "" {
		err = b.handleCallback(ctx, user, update, lang)
	} else if strings.HasPrefix(strings.TrimSpace(update.Text), "/") {
		err = b.handleCommand(ctx, user, update, lang)
	} else if token := b.awaitingToken(user.ID, update.ChatID); token != "" {
		err = b.handleCollectionReply(ctx, user, update, token, lang)
	} else if update.Document != nil {
		err = b.handleDocument(ctx, user, update, lang)
	} else {
		err = b.handleLinks(ctx, user, update, lang)
	}
	if err == nil {
		return nil
	}
	if replyErr := b.sendText(ctx, update.ChatID, b.t(lang, "bot.update_error")); replyErr != nil {
		return errors.Join(err, replyErr)
	}
	return err
}

func (b *TelegramBot) handleLinks(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	lang string,
) error {
	urls := extractTelegramLinks(update.Text)
	for _, raw := range urls {
		target, err := links.Parse(raw)
		if err != nil {
			continue
		}
		if !b.reservePreview(user.ID) {
			if err := b.sendText(ctx, update.ChatID, b.t(lang, "bot.preview_limit")); err != nil {
				return err
			}
			continue
		}
		preview, err := b.preview(ctx, user, update.ChatID, target.Canonical, lang)
		if err != nil {
			b.releasePreviewReservation(user.ID)
			key := "bot.preview_failed"
			switch {
			case errors.Is(err, domain.ErrBotCheck):
				key = "bot.preview_blocked"
			case errors.Is(err, errTelegramEntriesLimit):
				key = "bot.entries_limit"
			case errors.Is(err, context.DeadlineExceeded):
				key = "bot.preview_timeout"
			case errors.Is(err, domain.ErrLinkNotAllowed):
				key = "bot.link_not_allowed"
			case errors.Is(err, domain.ErrUnsafeLink):
				key = "bot.link_unsafe"
			}
			if sendErr := b.sendText(ctx, update.ChatID,
				b.t(lang, key, map[string]string{"url": botURL(raw)})); sendErr != nil {
				return sendErr
			}
			continue
		}
		message := telegramBoundedMessage(b.previewMessage(lang, preview))
		messageID, err := b.client.Send(ctx, update.ChatID, message)
		if err != nil {
			b.releasePreviewReservation(user.ID)
			return err
		}
		preview.MessageID = messageID
		b.mu.Lock()
		b.previews[preview.Token] = preview
		b.mu.Unlock()
		b.releasePreviewReservation(user.ID)
	}
	return nil
}

func (b *TelegramBot) preview(
	ctx context.Context,
	user TelegramUser,
	chatID int64,
	sourceURL string,
	lang string,
) (*telegramPreview, error) {
	resolveCtx, cancel := context.WithTimeout(ctx, b.resolveTimeout)
	defer cancel()
	select {
	case b.resolveSlots <- struct{}{}:
		defer func() { <-b.resolveSlots }()
	case <-resolveCtx.Done():
		return nil, resolveCtx.Err()
	}
	if b.urlPolicy != nil {
		if err := b.urlPolicy.Validate(resolveCtx, sourceURL, user.Role == TelegramRoleAdmin); err != nil {
			return nil, err
		}
	}
	entries, err := b.resolver.Entries(resolveCtx, sourceURL, b.defaultOptions.Fetch)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("no videos found")
	}
	if len(entries) > b.maxEntries {
		return nil, errTelegramEntriesLimit
	}
	first, err := b.resolver.Probe(resolveCtx, firstURL(entries, sourceURL), b.defaultOptions.Fetch)
	if err != nil {
		return nil, err
	}
	token, err := telegramToken()
	if err != nil {
		return nil, err
	}
	return &telegramPreview{
		Token:      token,
		UserID:     user.ID,
		ChatID:     chatID,
		SourceURL:  sourceURL,
		Entries:    append([]ports.Entry(nil), entries...),
		Options:    cloneJobOptions(b.defaultOptions).Durable(),
		Title:      first.Title,
		Site:       telegramSite(first.WebpageURL, first.Extractor),
		Duration:   time.Duration(first.Duration * float64(time.Second)),
		Size:       first.EstimatedSize(),
		VideoCount: len(entries),
		Language:   lang,
		CreatedAt:  b.now(),
	}, nil
}

func (b *TelegramBot) handleDocument(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	lang string,
) error {
	document := update.Document
	if !strings.EqualFold(filepath.Ext(document.Name), ".txt") {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.document_type"))
	}
	if document.Size > maxTelegramDocumentBytes {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.document_size"))
	}
	data, err := b.client.Download(ctx, document.ID)
	if err != nil {
		return err
	}
	if len(data) > maxTelegramDocumentBytes {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.document_size"))
	}
	lines := strings.Split(string(data), "\n")
	urls := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		urls = append(urls, line)
		if len(urls) >= maxTelegramLinks {
			break
		}
	}
	return b.handleLinks(ctx, user, ports.TelegramUpdate{
		UserID: user.ID, ChatID: update.ChatID, Text: strings.Join(urls, "\n"), LanguageCode: lang,
	}, lang)
}

func (b *TelegramBot) handleCommand(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	lang string,
) error {
	parts := strings.Fields(update.Text)
	if len(parts) == 0 {
		return nil
	}
	switch strings.ToLower(parts[0]) {
	case "/start":
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.start"))
	case "/help":
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.help"))
	case "/queue":
		return b.commandQueue(ctx, user, update, lang, false)
	case "/history":
		return b.commandQueue(ctx, user, update, lang, true)
	case "/job":
		return b.commandJob(ctx, user, update, lang, parts)
	case "/retry":
		return b.commandRetry(ctx, user, update, lang, parts)
	case "/cancel":
		return b.commandCancel(ctx, user, update, lang, parts)
	case "/stats":
		if user.Role != TelegramRoleAdmin {
			return b.sendText(ctx, update.ChatID, b.t(lang, "bot.admin_only"))
		}
		return b.commandStats(ctx, update.ChatID, lang)
	case "/lang":
		return b.commandLanguage(ctx, user, update.ChatID, lang, parts)
	case "/check":
		if user.Role != TelegramRoleAdmin {
			return b.sendText(ctx, update.ChatID, b.t(lang, "bot.admin_only"))
		}
		return b.commandCheck(ctx, update.ChatID, lang)
	case "/users":
		return b.commandUsers(ctx, user, update.ChatID, lang)
	default:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.unknown_command"))
	}
}

func (b *TelegramBot) commandQueue(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	lang string,
	history bool,
) error {
	filter := domain.JobFilter{}
	if user.Role != TelegramRoleAdmin {
		filter.UserID = user.ID
	}
	if history {
		filter.States = []domain.JobState{
			domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobCancelled,
		}
	} else {
		filter.States = []domain.JobState{
			domain.JobQueued, domain.JobLeased, domain.JobDownloading,
			domain.JobUploading, domain.JobVerifying, domain.JobBlocked,
		}
	}
	jobs, err := b.store.List(ctx, filter, domain.JobPage{Limit: 20})
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.jobs_empty"))
	}
	return b.sendText(ctx, update.ChatID, b.formatTelegramJobs(lang, jobs))
}

func (b *TelegramBot) commandJob(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	lang string,
	parts []string,
) error {
	if len(parts) != 2 {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_usage"))
	}
	job, err := b.store.Get(ctx, parts[1])
	if err != nil {
		if errors.Is(err, domain.ErrJobNotFound) {
			return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_missing"))
		}
		return err
	}
	if user.Role != TelegramRoleAdmin && job.UserID != user.ID {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_missing"))
	}
	return b.sendText(ctx, update.ChatID, b.formatTelegramJob(lang, job))
}

func (b *TelegramBot) commandRetry(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	lang string,
	parts []string,
) error {
	if len(parts) != 2 {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.retry_usage"))
	}
	job, err := b.ownedJob(ctx, user, parts[1])
	if err != nil {
		return b.jobAccessError(ctx, update.ChatID, lang, err)
	}
	switch job.State {
	case domain.JobDone, domain.JobSkipped, domain.JobQueued, domain.JobLeased,
		domain.JobDownloading, domain.JobUploading, domain.JobVerifying:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_not_retryable",
			map[string]string{"id": botText(job.ID)}))
	}
	if err := b.store.Retry(ctx, job.ID, b.now()); err != nil {
		return b.jobAccessError(ctx, update.ChatID, lang, err)
	}
	return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_retried", map[string]string{"id": botText(job.ID)}))
}

func (b *TelegramBot) commandCancel(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	lang string,
	parts []string,
) error {
	if len(parts) != 2 {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.cancel_usage"))
	}
	job, err := b.ownedJob(ctx, user, parts[1])
	if err != nil {
		return b.jobAccessError(ctx, update.ChatID, lang, err)
	}
	switch job.State {
	case domain.JobCancelled:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_already_cancelled",
			map[string]string{"id": botText(job.ID)}))
	case domain.JobDone, domain.JobSkipped:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_not_cancellable",
			map[string]string{"id": botText(job.ID)}))
	}
	if err := b.store.Cancel(ctx, job.ID); err != nil {
		return b.jobAccessError(ctx, update.ChatID, lang, err)
	}
	return b.sendText(ctx, update.ChatID, b.t(lang, "bot.job_cancelled", map[string]string{"id": botText(job.ID)}))
}

func (b *TelegramBot) commandStats(ctx context.Context, chatID int64, lang string) error {
	stats, err := b.store.Stats(ctx)
	if err != nil {
		return err
	}
	text := b.t(lang, "bot.stats", map[string]string{
		"total":     strconv.FormatInt(stats.Total, 10),
		"queued":    strconv.FormatInt(stats.ByState[domain.JobQueued], 10),
		"active":    countTelegramJobs(stats, domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying),
		"done":      strconv.FormatInt(stats.ByState[domain.JobDone], 10),
		"blocked":   strconv.FormatInt(stats.ByState[domain.JobBlocked], 10),
		"failed":    strconv.FormatInt(stats.ByState[domain.JobFailed], 10),
		"skipped":   strconv.FormatInt(stats.ByState[domain.JobSkipped], 10),
		"cancelled": strconv.FormatInt(stats.ByState[domain.JobCancelled], 10),
	})
	return b.sendText(ctx, chatID, text)
}

func (b *TelegramBot) commandLanguage(
	ctx context.Context,
	user TelegramUser,
	chatID int64,
	lang string,
	parts []string,
) error {
	if len(parts) == 1 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.language_usage"))
	}
	next := strings.ToLower(parts[1])
	supported := false
	for _, available := range b.bundle.Languages() {
		supported = supported || next == available
	}
	if len(parts) != 2 || !supported {
		return b.sendText(ctx, chatID, b.t(lang, "bot.language_usage"))
	}
	b.mu.Lock()
	b.languages[user.ID] = next
	b.mu.Unlock()
	return b.sendText(ctx, chatID, b.t(next, "bot.language_set"))
}

func (b *TelegramBot) commandCheck(ctx context.Context, chatID int64, lang string) error {
	if b.check == nil {
		return b.sendText(ctx, chatID, b.t(lang, "bot.check_unavailable"))
	}
	text, err := b.check(ctx)
	if err != nil {
		return err
	}
	return b.sendText(ctx, chatID, text)
}

func (b *TelegramBot) commandUsers(ctx context.Context, user TelegramUser, chatID int64, lang string) error {
	if user.Role != TelegramRoleAdmin {
		return b.sendText(ctx, chatID, b.t(lang, "bot.admin_only"))
	}
	lines := make([]string, 0, len(b.users))
	for _, configured := range b.users {
		lines = append(lines, fmt.Sprintf("%d: %s",
			configured.ID, b.t(lang, "bot.role."+configured.Role)))
	}
	return b.sendText(ctx, chatID, b.t(lang, "bot.users", map[string]string{"users": strings.Join(lines, "\n")}))
}

func (b *TelegramBot) handleCallback(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	lang string,
) error {
	if update.CallbackID != "" {
		if err := b.client.Answer(ctx, update.CallbackID); err != nil {
			return err
		}
	}
	data := update.CallbackData
	switch {
	case strings.HasPrefix(data, "archive:"):
		return b.callbackArchive(ctx, user, update, strings.TrimPrefix(data, "archive:"), lang)
	case strings.HasPrefix(data, "quality:"):
		return b.callbackQuality(ctx, user, update, strings.TrimPrefix(data, "quality:"), lang)
	case strings.HasPrefix(data, "streams:mux:"):
		return b.callbackStreams(ctx, user, update, strings.TrimPrefix(data, "streams:mux:"), domain.StreamsMux, lang)
	case strings.HasPrefix(data, "streams:separate:"):
		return b.callbackStreams(ctx, user, update, strings.TrimPrefix(data, "streams:separate:"), domain.StreamsSeparate, lang)
	case strings.HasPrefix(data, "collection:"):
		return b.callbackCollection(ctx, user, update, strings.TrimPrefix(data, "collection:"), lang)
	case strings.HasPrefix(data, "cancel:"):
		return b.callbackCancel(ctx, user, update, strings.TrimPrefix(data, "cancel:"), lang)
	default:
		return nil
	}
}

func (b *TelegramBot) callbackArchive(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	preview, ok := b.previewFor(user.ID, token)
	if !ok {
		return nil
	}
	if len(preview.Entries) > 1 && preview.Options.Collection == "" {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.collection_required"))
	}
	queued, err := b.enqueuePreview(ctx, user.ID, update.ChatID, preview)
	if errors.Is(err, errTelegramQueueLimit) {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.queue_limit"))
	}
	if err != nil {
		return err
	}
	b.deletePreview(token)
	text := b.t(lang, "bot.queued", map[string]string{"count": strconv.Itoa(queued)})
	return b.editMessage(ctx, update.ChatID, update.CallbackMessageID,
		ports.TelegramMessage{Text: text})
}

func (b *TelegramBot) callbackQuality(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	preview, ok := b.previewFor(user.ID, token)
	if !ok {
		return nil
	}
	return b.editMessage(ctx, update.ChatID, update.CallbackMessageID, ports.TelegramMessage{
		Text: b.t(lang, "bot.quality"),
		Buttons: [][]ports.TelegramButton{{
			{Text: b.t(lang, "bot.quality_mux"), CallbackData: "streams:mux:" + preview.Token},
			{Text: b.t(lang, "bot.quality_separate"), CallbackData: "streams:separate:" + preview.Token},
		}},
	})
}

func (b *TelegramBot) enqueuePreview(
	ctx context.Context,
	userID, chatID int64,
	preview *telegramPreview,
) (int, error) {
	b.queueMu.Lock()
	defer b.queueMu.Unlock()
	pending, err := b.store.List(ctx, domain.JobFilter{
		UserID: userID,
		States: []domain.JobState{
			domain.JobQueued, domain.JobLeased, domain.JobDownloading,
			domain.JobUploading, domain.JobVerifying, domain.JobBlocked,
		},
	}, domain.JobPage{Limit: b.maxQueued})
	if err != nil {
		return 0, err
	}
	urls := make(map[string]bool, len(pending)+len(preview.Entries))
	for _, job := range pending {
		urls[job.URL] = true
	}
	additions := 0
	for _, entry := range preview.Entries {
		if urls[entry.URL] {
			continue
		}
		urls[entry.URL] = true
		additions++
	}
	if len(pending)+additions > b.maxQueued {
		return 0, errTelegramQueueLimit
	}
	queued := 0
	for _, entry := range preview.Entries {
		_, err := b.store.Enqueue(ctx, domain.Job{
			URL:     entry.URL,
			Options: cloneJobOptions(preview.Options),
			UserID:  userID,
			ChatID:  chatID,
		})
		if err != nil {
			return queued, err
		}
		queued++
	}
	return queued, nil
}

func (b *TelegramBot) callbackStreams(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	token string,
	mode domain.StreamMode,
	lang string,
) error {
	preview, ok := b.previewFor(user.ID, token)
	if !ok {
		return nil
	}
	b.mu.Lock()
	stored := b.previews[token]
	if stored != nil {
		stored.Options.Fetch.Streams = mode
	}
	b.mu.Unlock()
	preview.Options.Fetch.Streams = mode
	return b.editMessage(ctx, update.ChatID, update.CallbackMessageID, b.previewMessage(lang, preview))
}

func (b *TelegramBot) callbackCollection(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	preview, ok := b.previewFor(user.ID, token)
	if !ok {
		return nil
	}
	b.mu.Lock()
	b.awaiting[telegramUserChat(user.ID, update.ChatID)] = preview.Token
	b.mu.Unlock()
	return b.sendText(ctx, update.ChatID, b.t(lang, "bot.collection_prompt"))
}

func (b *TelegramBot) callbackCancel(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	preview, ok := b.previewFor(user.ID, token)
	if !ok {
		return nil
	}
	b.deletePreview(preview.Token)
	return b.editMessage(ctx, update.ChatID, update.CallbackMessageID,
		ports.TelegramMessage{Text: b.t(lang, "bot.cancelled")})
}

func (b *TelegramBot) handleCollectionReply(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	token string,
	lang string,
) error {
	collection := strings.TrimSpace(update.Text)
	preview, ok := b.previewFor(user.ID, token)
	if !ok {
		b.clearAwaiting(user.ID, update.ChatID)
		return nil
	}
	if !validTelegramCollection(collection) {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.collection_invalid"))
	}
	b.mu.Lock()
	stored := b.previews[token]
	if stored != nil {
		stored.Options.Collection = collection
	}
	delete(b.awaiting, telegramUserChat(user.ID, update.ChatID))
	b.mu.Unlock()
	preview.Options.Collection = collection
	return b.editMessage(ctx, update.ChatID, preview.MessageID, b.previewMessage(lang, preview))
}

// Progress implements ports.Notifier and sends or throttles one editable
// progress message for a bot-created job.
func (b *TelegramBot) Progress(ctx context.Context, job *domain.Job) error {
	if job.ChatID == 0 {
		return nil
	}
	now := b.now()
	b.mu.Lock()
	last := b.lastEdit[job.ID]
	throttled := job.MessageID != 0 && now.Sub(last) < b.EditInterval
	b.mu.Unlock()
	if throttled {
		return nil
	}
	lang := b.language(b.users[job.UserID], "")
	text := b.t(lang, "bot.progress."+string(job.State),
		map[string]string{"name": botText(first(job.Identifier, job.URL))})
	message := ports.TelegramMessage{Text: text}
	if err := b.sendOrEdit(ctx, job, message); err != nil {
		return err
	}
	b.mu.Lock()
	b.lastEdit[job.ID] = now
	b.mu.Unlock()
	return nil
}

// Complete implements ports.Notifier and ends the editable progress message
// with an archive.org link or a localized, secret-free outcome.
func (b *TelegramBot) Complete(ctx context.Context, job *domain.Job) error {
	defer b.forgetProgress(job.ID)
	if job.ChatID == 0 {
		return nil
	}
	lang := b.language(b.users[job.UserID], "")
	text := b.completionText(lang, *job)
	return b.sendOrEdit(ctx, job, ports.TelegramMessage{Text: text})
}

func (b *TelegramBot) sendOrEdit(ctx context.Context, job *domain.Job, message ports.TelegramMessage) error {
	message = telegramBoundedMessage(message)
	if job.MessageID == 0 {
		id, err := b.client.Send(ctx, job.ChatID, message)
		if err != nil {
			return err
		}
		job.MessageID = id
		return nil
	}
	return b.client.Edit(ctx, job.ChatID, job.MessageID, message)
}

func (b *TelegramBot) completionText(lang string, job domain.Job) string {
	switch job.State {
	case domain.JobDone:
		return b.t(lang, "bot.done", map[string]string{"url": botURL(job.ItemURL)})
	case domain.JobSkipped:
		if job.ItemURL != "" {
			return b.t(lang, "bot.skipped_link", map[string]string{"url": botURL(job.ItemURL)})
		}
		return b.t(lang, "bot.skipped")
	case domain.JobCancelled:
		return b.t(lang, "bot.cancelled")
	case domain.JobBlocked:
		return b.t(lang, "bot.blocked", map[string]string{"reason": b.blockedReason(lang, job.ErrorKind)})
	default:
		return b.t(lang, "bot.failed")
	}
}

func (b *TelegramBot) blockedReason(lang, kind string) string {
	switch kind {
	case "bot_check":
		return b.t(lang, "bot.reason_bot_check")
	case "age_restricted":
		return b.t(lang, "bot.reason_age")
	case "needs_space":
		return b.t(lang, "bot.reason_space")
	case "data_cap":
		return b.t(lang, "bot.reason_data_cap")
	default:
		return b.t(lang, "bot.reason_generic")
	}
}

func (b *TelegramBot) previewMessage(lang string, preview *telegramPreview) ports.TelegramMessage {
	return ports.TelegramMessage{
		Text: b.t(lang, "bot.preview", map[string]string{
			"title":       botText(preview.Title),
			"site":        botURL(preview.Site),
			"duration":    preview.Duration.Round(time.Second).String(),
			"size":        humanBytes(preview.Size),
			"collection":  botText(preview.Options.Collection),
			"video_count": strconv.Itoa(preview.VideoCount),
			"streams":     string(preview.Options.Fetch.Mode()),
		}),
		Buttons: [][]ports.TelegramButton{
			{{Text: b.t(lang, "bot.button_archive"), CallbackData: "archive:" + preview.Token}},
			{
				{Text: b.t(lang, "bot.button_quality"), CallbackData: "quality:" + preview.Token},
				{Text: b.t(lang, "bot.button_collection"), CallbackData: "collection:" + preview.Token},
			},
			{{Text: b.t(lang, "bot.button_cancel"), CallbackData: "cancel:" + preview.Token}},
		},
	}
}

func (b *TelegramBot) user(id int64) (TelegramUser, bool) {
	user, ok := b.users[id]
	return user, ok
}

func (b *TelegramBot) language(user TelegramUser, detected string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if saved := b.languages[user.ID]; saved != "" {
		return saved
	}
	lang := user.Language
	if lang == "" {
		lang = strings.ToLower(strings.SplitN(detected, "-", 2)[0])
	}
	for _, supported := range b.bundle.Languages() {
		if lang == supported {
			b.languages[user.ID] = lang
			return lang
		}
	}
	b.languages[user.ID] = i18n.Fallback
	return i18n.Fallback
}

func (b *TelegramBot) ownedJob(ctx context.Context, user TelegramUser, id string) (domain.Job, error) {
	job, err := b.store.Get(ctx, id)
	if err != nil {
		return domain.Job{}, err
	}
	if user.Role != TelegramRoleAdmin && job.UserID != user.ID {
		return domain.Job{}, domain.ErrJobNotFound
	}
	return job, nil
}

func (b *TelegramBot) jobAccessError(ctx context.Context, chatID int64, lang string, err error) error {
	if errors.Is(err, domain.ErrJobNotFound) {
		return b.sendText(ctx, chatID, b.t(lang, "bot.job_missing"))
	}
	return err
}

func (b *TelegramBot) sendText(ctx context.Context, chatID int64, text string) error {
	for _, page := range telegramTextPages(text) {
		if _, err := b.client.Send(ctx, chatID, ports.TelegramMessage{Text: page}); err != nil {
			return err
		}
	}
	return nil
}

func (b *TelegramBot) editMessage(
	ctx context.Context,
	chatID, messageID int64,
	message ports.TelegramMessage,
) error {
	return b.client.Edit(ctx, chatID, messageID, telegramBoundedMessage(message))
}

func (b *TelegramBot) t(lang, key string, args ...map[string]string) string {
	var values map[string]string
	if len(args) > 0 {
		values = args[0]
	}
	return b.bundle.T(lang, key, values)
}

func (b *TelegramBot) previewFor(userID int64, token string) (*telegramPreview, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prunePreviewsLocked(b.now())
	preview, ok := b.previews[token]
	if !ok || preview.UserID != userID {
		return nil, false
	}
	copy := *preview
	copy.Entries = append([]ports.Entry(nil), preview.Entries...)
	copy.Options = cloneJobOptions(preview.Options)
	return &copy, true
}

func (b *TelegramBot) deletePreview(token string) {
	b.mu.Lock()
	b.prunePreviewsLocked(b.now())
	delete(b.previews, token)
	b.mu.Unlock()
}

func (b *TelegramBot) reservePreview(userID int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prunePreviewsLocked(b.now())
	pending := b.reservations[userID]
	for _, preview := range b.previews {
		if preview.UserID == userID {
			pending++
		}
	}
	if pending >= b.maxPreviews {
		return false
	}
	b.reservations[userID]++
	return true
}

func (b *TelegramBot) prunePreviews() {
	b.mu.Lock()
	b.prunePreviewsLocked(b.now())
	b.mu.Unlock()
}

func (b *TelegramBot) releasePreviewReservation(userID int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reservations[userID] <= 1 {
		delete(b.reservations, userID)
		return
	}
	b.reservations[userID]--
}

func (b *TelegramBot) prunePreviewsLocked(now time.Time) {
	for token, preview := range b.previews {
		if preview.CreatedAt.IsZero() || now.Before(preview.CreatedAt.Add(b.previewTTL)) {
			continue
		}
		delete(b.previews, token)
		for key, awaiting := range b.awaiting {
			if awaiting == token {
				delete(b.awaiting, key)
			}
		}
	}
}

func (b *TelegramBot) forgetProgress(jobID string) {
	b.mu.Lock()
	delete(b.lastEdit, jobID)
	b.mu.Unlock()
}

func (b *TelegramBot) awaitingToken(userID, chatID int64) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.awaiting[telegramUserChat(userID, chatID)]
}

func (b *TelegramBot) clearAwaiting(userID, chatID int64) {
	b.mu.Lock()
	delete(b.awaiting, telegramUserChat(userID, chatID))
	b.mu.Unlock()
}

func (b *TelegramBot) now() time.Time {
	return b.Now().UTC()
}

func telegramUserChat(userID, chatID int64) string {
	return strconv.FormatInt(userID, 10) + ":" + strconv.FormatInt(chatID, 10)
}

func telegramToken() (string, error) {
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("generate Telegram callback token: %w", err)
	}
	return hex.EncodeToString(random[:]), nil
}

func extractTelegramLinks(text string) []string {
	seen := make(map[string]bool)
	var linksFound []string
	for _, raw := range strings.Fields(text) {
		token := strings.Trim(raw, "<>()[]{}.,!?;:'\"")
		if !strings.HasPrefix(token, "http://") && !strings.HasPrefix(token, "https://") &&
			!strings.HasPrefix(token, "@") {
			continue
		}
		target, err := links.Parse(token)
		if err != nil || seen[target.Canonical] {
			continue
		}
		seen[target.Canonical] = true
		linksFound = append(linksFound, target.Canonical)
		if len(linksFound) >= maxTelegramLinks {
			break
		}
	}
	return linksFound
}

func firstURL(entries []ports.Entry, fallback string) string {
	for _, entry := range entries {
		if entry.URL != "" {
			return entry.URL
		}
	}
	return fallback
}

func telegramSite(raw, fallback string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return fallback
}

func (b *TelegramBot) formatTelegramJobs(lang string, jobs []domain.Job) string {
	lines := make([]string, len(jobs))
	for i, job := range jobs {
		lines[i] = b.formatTelegramJob(lang, job)
	}
	return strings.Join(lines, "\n\n")
}

func (b *TelegramBot) formatTelegramJob(lang string, job domain.Job) string {
	return b.t(lang, "bot.job_line", map[string]string{
		"state":    botText(string(job.State)),
		"id":       botText(job.ID),
		"url":      botURL(job.URL),
		"item_url": botURL(job.ItemURL),
		"error":    botText(job.ErrorKind),
	})
}

func countTelegramJobs(stats domain.JobStats, states ...domain.JobState) string {
	var total int64
	for _, state := range states {
		total += stats.ByState[state]
	}
	return strconv.FormatInt(total, 10)
}

func botText(value string) string {
	value = sanitizeBotText(value)
	value = strings.Join(strings.Fields(value), " ")
	value = strings.NewReplacer(
		"@", "＠",
		"/", "／",
		".", "．",
	).Replace(value)
	return boundBotText(value)
}

func botURL(value string) string {
	return boundBotText(sanitizeBotText(value))
}

func sanitizeBotText(value string) string {
	return strings.Map(func(r rune) rune {
		if isBidiOrZeroWidth(r) {
			return -1
		}
		if unicode.IsControl(r) || (r >= 0x80 && r <= 0x9f) {
			return ' '
		}
		return r
	}, value)
}

func boundBotText(value string) string {
	runes := []rune(value)
	if len(runes) > maxTelegramTextRunes {
		return string(runes[:maxTelegramTextRunes])
	}
	return value
}

func isBidiOrZeroWidth(r rune) bool {
	switch {
	case r >= 0x200b && r <= 0x200f:
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2060 && r <= 0x206f:
		return true
	case r == 0x061c || r == 0xfeff:
		return true
	default:
		return false
	}
}

func telegramBoundedMessage(message ports.TelegramMessage) ports.TelegramMessage {
	text := telegramMessageText(message.Text)
	var bounded strings.Builder
	units := 0
	for _, r := range text {
		length := utf16.RuneLen(r)
		if units+length > maxTelegramMessageUTF16 {
			break
		}
		bounded.WriteRune(r)
		units += length
	}
	message.Text = bounded.String()
	return message
}

func telegramTextPages(value string) []string {
	value = telegramMessageText(value)
	if value == "" {
		return []string{""}
	}
	pages := make([]string, 0, 1+telegramUTF16Units(value)/maxTelegramMessageUTF16)
	var page strings.Builder
	units := 0
	for _, r := range value {
		length := utf16.RuneLen(r)
		if units+length > maxTelegramMessageUTF16 && page.Len() > 0 {
			pages = append(pages, page.String())
			page.Reset()
			units = 0
		}
		page.WriteRune(r)
		units += length
	}
	return append(pages, page.String())
}

func telegramMessageText(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || !unicode.IsControl(r) && (r < 0x80 || r > 0x9f) {
			return r
		}
		return -1
	}, value)
}

func telegramUTF16Units(value string) int {
	units := 0
	for _, r := range value {
		units += utf16.RuneLen(r)
	}
	return units
}

func humanBytes(size int64) string {
	if size <= 0 {
		return "-"
	}
	const unit = 1024
	if size < unit {
		return strconv.FormatInt(size, 10) + " B"
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	value := float64(size)
	index := 0
	for value >= unit && index < len(units)-1 {
		value /= unit
		index++
	}
	return fmt.Sprintf("%.1f %s", value, units[index])
}

func validTelegramCollection(collection string) bool {
	if collection == "" || len(collection) > 200 {
		return false
	}
	for _, r := range collection {
		letter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		digit := r >= '0' && r <= '9'
		if !letter && !digit && r != '_' && r != '-' && r != '.' {
			return false
		}
	}
	return true
}

func cloneJobOptions(options domain.JobOptions) domain.JobOptions {
	cloned := options
	if options.Meta != nil {
		cloned.Meta = make(map[string][]string, len(options.Meta))
		for key, values := range options.Meta {
			cloned.Meta[key] = append([]string(nil), values...)
		}
	}
	return cloned
}

func positiveOrDefault(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}

func positiveDurationOrDefault(value, fallback time.Duration) time.Duration {
	if value > 0 {
		return value
	}
	return fallback
}

var _ ports.Notifier = (*TelegramBot)(nil)
