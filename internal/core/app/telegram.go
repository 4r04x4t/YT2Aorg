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
	maxTelegramText             = 8_000
)

// TelegramUser is one configured Telegram identity.
type TelegramUser struct {
	ID       int64
	Role     string
	Language string
}

// TelegramBotOptions configures the transport-independent bot use case.
type TelegramBotOptions struct {
	Store    ports.JobStore
	Resolver ports.Resolver
	Client   ports.TelegramClient
	Users    []TelegramUser
	// Channels enables /channels registration and lifecycle commands.
	Channels       *ChannelManager
	DefaultOptions domain.JobOptions
	// Check runs the existing system readiness checks. Empty means /check is
	// not configured.
	Check func(context.Context) (string, error)
	// Bundle is optional; nil loads the embedded English and Hungarian
	// catalogs.
	Bundle *i18n.Bundle
	// Now and EditInterval are replaceable for progress-throttling tests.
	Now          func() time.Time
	EditInterval time.Duration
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
	channels       *ChannelManager

	Now          func() time.Time
	EditInterval time.Duration

	mu        sync.Mutex
	languages map[int64]string
	previews  map[string]*telegramPreview
	awaiting  map[string]string
	lastEdit  map[string]time.Time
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
	Kind       domain.JobKind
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
	return &TelegramBot{
		store:          options.Store,
		resolver:       options.Resolver,
		client:         options.Client,
		check:          options.Check,
		bundle:         bundle,
		defaultOptions: cloneJobOptions(options.DefaultOptions),
		users:          users,
		channels:       options.Channels,
		Now:            now,
		EditInterval:   interval,
		languages:      make(map[int64]string),
		previews:       make(map[string]*telegramPreview),
		awaiting:       make(map[string]string),
		lastEdit:       make(map[string]time.Time),
	}, nil
}

// Handle processes one transport-neutral Telegram update. Unlisted users get
// no response and no queue access.
func (b *TelegramBot) Handle(ctx context.Context, update ports.TelegramUpdate) error {
	user, allowed := b.user(update.UserID)
	if !allowed {
		return nil
	}
	lang := b.language(user, update.LanguageCode)
	if update.CallbackData != "" {
		return b.handleCallback(ctx, user, update, lang)
	}
	if token := b.awaitingToken(user.ID, update.ChatID); token != "" {
		return b.handleCollectionReply(ctx, user, update, token, lang)
	}
	if strings.HasPrefix(strings.TrimSpace(update.Text), "/") {
		return b.handleCommand(ctx, user, update, lang)
	}
	if update.Document != nil {
		return b.handleDocument(ctx, user, update, lang)
	}
	return b.handleLinks(ctx, user, update, lang)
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
		preview, err := b.preview(ctx, user, update.ChatID, target.Canonical, lang)
		if err != nil {
			key := "bot.preview_failed"
			if errors.Is(err, domain.ErrBotCheck) {
				key = "bot.preview_blocked"
			}
			_, sendErr := b.client.Send(ctx, update.ChatID, ports.TelegramMessage{
				Text: b.t(lang, key, map[string]string{"url": botText(raw)}),
			})
			if sendErr != nil {
				return sendErr
			}
			continue
		}
		message := b.previewMessage(lang, preview)
		messageID, err := b.client.Send(ctx, update.ChatID, message)
		if err != nil {
			return err
		}
		preview.MessageID = messageID
		b.mu.Lock()
		b.previews[preview.Token] = preview
		b.mu.Unlock()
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
	entries, err := b.resolver.Entries(ctx, sourceURL, b.defaultOptions.Fetch)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("no videos found")
	}
	first, err := b.resolver.Probe(ctx, firstURL(entries, sourceURL), b.defaultOptions.Fetch)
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
		Options:    cloneJobOptions(b.defaultOptions),
		Title:      first.Title,
		Site:       telegramSite(first.WebpageURL, first.Extractor),
		Duration:   time.Duration(first.Duration * float64(time.Second)),
		Size:       first.EstimatedSize(),
		VideoCount: len(entries),
		Language:   lang,
		Kind:       observerJobKind(first),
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
		return b.commandStats(ctx, update.ChatID, lang)
	case "/lang":
		return b.commandLanguage(ctx, user, update.ChatID, lang, parts)
	case "/check":
		return b.commandCheck(ctx, update.ChatID, lang)
	case "/channels":
		return b.commandChannels(ctx, user, update, lang, parts)
	case "/users":
		return b.commandUsers(ctx, user, update.ChatID, lang)
	default:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.unknown_command"))
	}
}

func (b *TelegramBot) commandChannels(
	ctx context.Context,
	user TelegramUser,
	update ports.TelegramUpdate,
	lang string,
	parts []string,
) error {
	if b.channels == nil {
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.channels_unavailable"))
	}
	action := "list"
	if len(parts) > 1 {
		action = strings.ToLower(parts[1])
	}
	switch action {
	case "list":
		return b.channelList(ctx, user, update.ChatID, lang)
	case "add":
		return b.channelAdd(ctx, user, update.ChatID, lang, parts)
	case "pause", "resume", "remove":
		return b.channelAction(ctx, user, update.ChatID, lang, action, parts)
	case "set":
		return b.channelSet(ctx, user, update.ChatID, lang, parts)
	default:
		return b.sendText(ctx, update.ChatID, b.t(lang, "bot.channels_usage"))
	}
}

func (b *TelegramBot) channelList(
	ctx context.Context,
	user TelegramUser,
	chatID int64,
	lang string,
) error {
	filter := domain.ChannelFilter{}
	if user.Role != TelegramRoleAdmin {
		filter.UserID = user.ID
	}
	channels, err := b.channels.List(ctx, filter, domain.ChannelPage{Limit: 20})
	if err != nil {
		return err
	}
	if len(channels) == 0 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_empty"))
	}
	lines := make([]string, len(channels))
	for i, channel := range channels {
		lines[i] = b.t(lang, "bot.channel_line", map[string]string{
			"id":         botText(channel.ID),
			"collection": botText(channel.Collection),
			"state":      botText(mapChannelState(channel.Auto, channel.Paused)),
		})
	}
	return b.sendText(ctx, chatID, strings.Join(lines, "\n"))
}

func (b *TelegramBot) channelAdd(
	ctx context.Context,
	user TelegramUser,
	chatID int64,
	lang string,
	parts []string,
) error {
	if len(parts) < 4 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_usage"))
	}
	options, auto, err := parseTelegramChannelOptions(parts[4:])
	if err != nil {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_invalid"))
	}
	channel, err := b.channels.Add(ctx, ChannelAdd{
		URL: parts[2], Collection: parts[3], Options: options,
		Auto: auto, UserID: user.ID, ChatID: chatID,
	})
	if err != nil {
		return err
	}
	return b.sendText(ctx, chatID, b.t(lang, "bot.channel_added", map[string]string{
		"id": botText(channel.ID),
	}))
}

func (b *TelegramBot) channelAction(
	ctx context.Context,
	user TelegramUser,
	chatID int64,
	lang, action string,
	parts []string,
) error {
	if len(parts) != 3 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_usage"))
	}
	channel, err := b.ownedChannel(ctx, user, parts[2])
	if err != nil {
		return b.channelAccessError(ctx, chatID, lang, err)
	}
	switch action {
	case "pause":
		err = b.channels.Pause(ctx, channel.ID)
	case "resume":
		err = b.channels.Resume(ctx, channel.ID)
	case "remove":
		err = b.channels.Remove(ctx, channel.ID)
	}
	if err != nil {
		return err
	}
	return b.sendText(ctx, chatID, b.t(lang, "bot.channel_action", map[string]string{
		"id": botText(channel.ID), "action": botText(action),
	}))
}

func (b *TelegramBot) channelSet(
	ctx context.Context,
	user TelegramUser,
	chatID int64,
	lang string,
	parts []string,
) error {
	if len(parts) < 4 {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_usage"))
	}
	channel, err := b.ownedChannel(ctx, user, parts[2])
	if err != nil {
		return b.channelAccessError(ctx, chatID, lang, err)
	}
	if err := applyTelegramChannelValues(&channel, parts[3:]); err != nil {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channels_invalid"))
	}
	if err := b.channels.Update(ctx, channel); err != nil {
		return err
	}
	return b.sendText(ctx, chatID, b.t(lang, "bot.channel_updated", map[string]string{
		"id": botText(channel.ID),
	}))
}

func (b *TelegramBot) ownedChannel(
	ctx context.Context,
	user TelegramUser,
	id string,
) (domain.Channel, error) {
	channel, err := b.channels.Get(ctx, id)
	if err != nil {
		return domain.Channel{}, err
	}
	if user.Role != TelegramRoleAdmin && channel.UserID != user.ID {
		return domain.Channel{}, domain.ErrChannelNotFound
	}
	return channel, nil
}

func (b *TelegramBot) channelAccessError(
	ctx context.Context,
	chatID int64,
	lang string,
	err error,
) error {
	if errors.Is(err, domain.ErrChannelNotFound) {
		return b.sendText(ctx, chatID, b.t(lang, "bot.channel_missing"))
	}
	return err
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
	if err := b.store.Retry(ctx, job.ID, b.now()); err != nil {
		return err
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
	if err := b.store.Cancel(ctx, job.ID); err != nil {
		return err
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
	return b.sendText(ctx, chatID, botText(text))
}

func (b *TelegramBot) commandUsers(ctx context.Context, user TelegramUser, chatID int64, lang string) error {
	if user.Role != TelegramRoleAdmin {
		return b.sendText(ctx, chatID, b.t(lang, "bot.admin_only"))
	}
	lines := make([]string, 0, len(b.users))
	for _, configured := range b.users {
		lines = append(lines, fmt.Sprintf("%d: %s", configured.ID, configured.Role))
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
	queued := 0
	for _, entry := range preview.Entries {
		_, err := b.store.Enqueue(ctx, domain.Job{
			URL:     entry.URL,
			Kind:    preview.Kind,
			Options: cloneJobOptions(preview.Options),
			UserID:  user.ID,
			ChatID:  update.ChatID,
		})
		if err != nil {
			return err
		}
		queued++
	}
	b.deletePreview(token)
	text := b.t(lang, "bot.queued", map[string]string{"count": strconv.Itoa(queued)})
	return b.client.Edit(ctx, update.ChatID, update.CallbackMessageID,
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
	return b.client.Edit(ctx, update.ChatID, update.CallbackMessageID, ports.TelegramMessage{
		Text: b.t(lang, "bot.quality"),
		Buttons: [][]ports.TelegramButton{{
			{Text: b.t(lang, "bot.quality_mux"), CallbackData: "streams:mux:" + preview.Token},
			{Text: b.t(lang, "bot.quality_separate"), CallbackData: "streams:separate:" + preview.Token},
		}},
	})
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
	return b.client.Edit(ctx, update.ChatID, update.CallbackMessageID, b.previewMessage(lang, preview))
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
	return b.client.Edit(ctx, update.ChatID, update.CallbackMessageID,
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
	return b.client.Edit(ctx, update.ChatID, preview.MessageID, b.previewMessage(lang, preview))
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
	if job.ChatID == 0 {
		return nil
	}
	lang := b.language(b.users[job.UserID], "")
	text := b.completionText(lang, *job)
	return b.sendOrEdit(ctx, job, ports.TelegramMessage{Text: text})
}

func (b *TelegramBot) sendOrEdit(ctx context.Context, job *domain.Job, message ports.TelegramMessage) error {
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
		return b.t(lang, "bot.done", map[string]string{"url": botText(job.ItemURL)})
	case domain.JobSkipped:
		if job.ItemURL != "" {
			return b.t(lang, "bot.skipped_link", map[string]string{"url": botText(job.ItemURL)})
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
			"site":        botText(preview.Site),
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
	_, err := b.client.Send(ctx, chatID, ports.TelegramMessage{Text: botText(text)})
	return err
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
	delete(b.previews, token)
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
		"url":      botText(job.URL),
		"item_url": botText(job.ItemURL),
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
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || (r >= 0x80 && r <= 0x9f) {
			return -1
		}
		return r
	}, value)
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) > maxTelegramText {
		return string(runes[:maxTelegramText])
	}
	return value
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

func parseTelegramChannelOptions(values []string) (domain.ChannelOptions, bool, error) {
	options := domain.ChannelOptions{}
	auto := true
	for _, value := range values {
		key, raw, ok := strings.Cut(value, "=")
		if !ok {
			return domain.ChannelOptions{}, false, errors.New("channel option lacks '='")
		}
		if err := applyTelegramChannelOption(&options, &auto, key, raw); err != nil {
			return domain.ChannelOptions{}, false, err
		}
	}
	return options, auto, nil
}

func applyTelegramChannelOption(
	options *domain.ChannelOptions,
	auto *bool,
	key, raw string,
) error {
	switch key {
	case "sections", "cron", "quiet", "chat":
		return applyTelegramChannelTextOption(options, key, raw)
	case "interval", "delay":
		return applyTelegramChannelDurationOption(options, key, raw)
	case "max-videos", "max-bytes":
		return applyTelegramChannelLimitOption(options, key, raw)
	case "backfill":
		value, err := strconv.ParseBool(raw)
		options.Backfill = value
		return err
	case "auto":
		value, err := strconv.ParseBool(raw)
		*auto = value
		return err
	default:
		return fmt.Errorf("unknown channel option %q", key)
	}
}

func applyTelegramChannelTextOption(
	options *domain.ChannelOptions,
	key, raw string,
) error {
	switch key {
	case "sections":
		options.Sections = strings.Split(raw, ",")
	case "cron":
		options.Cron = raw
	case "quiet":
		start, end, ok := strings.Cut(raw, "-")
		if !ok {
			return errors.New("quiet hours must be HH:MM-HH:MM")
		}
		options.QuietStart, options.QuietEnd = start, end
	case "chat":
		options.Chat = domain.ChatMode(raw)
	}
	return nil
}

func applyTelegramChannelDurationOption(
	options *domain.ChannelOptions,
	key, raw string,
) error {
	duration, err := time.ParseDuration(raw)
	if err != nil {
		return err
	}
	if key == "interval" {
		options.Interval = duration
	} else {
		options.Delay = duration
	}
	return nil
}

func applyTelegramChannelLimitOption(
	options *domain.ChannelOptions,
	key, raw string,
) error {
	count, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return err
	}
	if key == "max-videos" {
		options.DailyVideos = int(count)
	} else {
		options.DailyBytes = count
	}
	return nil
}

func applyTelegramChannelValues(channel *domain.Channel, values []string) error {
	for _, value := range values {
		key, raw, ok := strings.Cut(value, "=")
		if !ok {
			return errors.New("channel option lacks '='")
		}
		handled, err := applyTelegramChannelBasicValue(channel, key, raw)
		if err != nil {
			return err
		}
		if handled {
			continue
		}
		options, _, err := parseTelegramChannelOptions([]string{value})
		if err != nil {
			return err
		}
		if err := assignTelegramChannelOption(&channel.Options, key, options); err != nil {
			return err
		}
	}
	return nil
}

func applyTelegramChannelBasicValue(channel *domain.Channel, key, raw string) (bool, error) {
	switch key {
	case "collection":
		channel.Collection = raw
	case "auto":
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return false, err
		}
		channel.Auto = parsed
	case "paused":
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return false, err
		}
		channel.Paused = parsed
	default:
		return false, nil
	}
	return true, nil
}

func assignTelegramChannelOption(
	options *domain.ChannelOptions,
	key string,
	parsed domain.ChannelOptions,
) error {
	switch key {
	case "sections":
		options.Sections = parsed.Sections
	case "interval":
		options.Interval, options.Cron = parsed.Interval, ""
	case "cron":
		options.Cron, options.Interval = parsed.Cron, 0
	case "quiet":
		options.QuietStart, options.QuietEnd = parsed.QuietStart, parsed.QuietEnd
	case "delay":
		options.Delay = parsed.Delay
	case "max-videos":
		options.DailyVideos = parsed.DailyVideos
	case "max-bytes":
		options.DailyBytes = parsed.DailyBytes
	case "backfill":
		options.Backfill = parsed.Backfill
	case "chat":
		options.Chat = parsed.Chat
	default:
		return fmt.Errorf("unknown channel option %q", key)
	}
	return nil
}

func mapChannelState(auto, paused bool) string {
	switch {
	case paused:
		return "paused"
	case auto:
		return "automatic"
	default:
		return "manual"
	}
}

var _ ports.Notifier = (*TelegramBot)(nil)
