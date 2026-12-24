package bot

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// retryCallback starts the callback data of a Retry button; the job ID follows.
const retryCallback = "retry:"

// archiveResult tells what the Archive button did with every video.
type archiveResult struct {
	// queued are the jobs this tap created.
	queued []domain.Job
	// existing are unfinished jobs, of any user, that the links already had.
	existing []domain.Job
	// notRecorded counts streams whose link is being archived as an ordinary
	// video right now, so that no recording could be queued.
	notRecorded int
	// noRoom counts videos that did not fit the user's queue limit.
	noRoom int
}

func (b *Bot) enqueuePreview(
	ctx context.Context,
	userID, chatID int64,
	preview *telegramPreview,
) (archiveResult, error) {
	b.queueMu.Lock()
	defer b.queueMu.Unlock()
	var result archiveResult
	active, err := b.activeURLs(ctx, userID)
	if err != nil {
		return result, err
	}
	room := b.maxQueued - len(active)
	seen := make(map[string]bool, len(preview.Entries))
	for _, entry := range preview.Entries {
		if seen[entry.URL] {
			continue
		}
		seen[entry.URL] = true
		if !active[entry.URL] && room <= 0 {
			result.noRoom++
			continue
		}
		wanted := b.entryJob(preview, entry.URL)
		wanted.UserID, wanted.ChatID = userID, chatID
		job, err := b.store.Enqueue(ctx, wanted)
		if err != nil {
			return result, err
		}
		if !job.Existing {
			result.queued = append(result.queued, job)
			room--
			continue
		}
		result.existing = append(result.existing, job)
		if wanted.Kind == domain.JobLive && job.Kind != domain.JobLive {
			result.notRecorded++
		}
	}
	return result, nil
}

// entryJob describes the job for one entry: a recording for a live or scheduled
// stream, otherwise an ordinary video. The kind stays empty for an entry that
// was not looked up, so that an existing job for it keeps its kind.
func (b *Bot) entryJob(preview *telegramPreview, url string) domain.Job {
	video := preview.Videos[url]
	job := domain.Job{URL: url, Kind: video.Kind, Options: cloneJobOptions(preview.Options)}
	if at := video.StartsAt.Add(-streamLeadTime); video.Upcoming && at.After(b.now()) {
		job.NotBefore = at
	}
	return job
}

// activeURLs returns the links of a user's unfinished jobs. The store limits
// the size of a page, so it reads them page by page.
func (b *Bot) activeURLs(ctx context.Context, userID int64) (map[string]bool, error) {
	filter := domain.JobFilter{UserID: userID, States: unfinishedStates()}
	urls := make(map[string]bool)
	for offset := 0; ; offset += jobPageSize {
		jobs, err := b.store.List(ctx, filter, domain.JobPage{Limit: jobPageSize, Offset: offset})
		if err != nil {
			return nil, err
		}
		for _, job := range jobs {
			urls[job.URL] = true
		}
		if len(jobs) < jobPageSize {
			return urls, nil
		}
	}
}

func unfinishedStates() []domain.JobState {
	return []domain.JobState{
		domain.JobQueued, domain.JobLeased, domain.JobDownloading,
		domain.JobUploading, domain.JobVerifying, domain.JobBlocked,
	}
}

func (b *Bot) queueLimitText(lang string) string {
	return b.t(lang, "bot.queue_limit", map[string]string{"limit": strconv.Itoa(b.maxQueued)})
}

// mayManage reports whether user may see and control job.
func mayManage(user User, job domain.Job) bool {
	return user.Role == RoleAdmin || job.UserID == user.ID
}

// archiveReply explains the outcome: first what happened to all links, then the
// jobs that existed before, which can fill several messages. Jobs of other users
// are only counted, so that a user learns nothing about them.
func (b *Bot) archiveReply(lang string, user User, result archiveResult) ports.TelegramMessage {
	var lines []string
	if len(result.queued) > 0 {
		lines = append(lines, b.queuedText(lang, result.queued))
	}
	var own []domain.Job
	for _, job := range result.existing {
		if mayManage(user, job) {
			own = append(own, job)
		}
	}
	if result.noRoom > 0 {
		lines = append(lines, b.bundle.N(lang, "bot.queue_partial", result.noRoom,
			map[string]string{"limit": strconv.Itoa(b.maxQueued)}))
	}
	if others := len(result.existing) - len(own); others > 0 {
		lines = append(lines, b.bundle.N(lang, "bot.existing_other", others, nil))
	}
	if result.notRecorded > 0 {
		lines = append(lines, b.t(lang, "bot.existing_not_live"))
	}
	var buttons [][]ports.TelegramButton
	if len(own) > 0 {
		lines = append(lines, b.existingText(lang, own))
		if len(own) == 1 {
			buttons = b.retryButtons(lang, own[0])
		}
	}
	return ports.TelegramMessage{Text: strings.Join(lines, "\n\n"), Buttons: buttons}
}

func (b *Bot) queuedText(lang string, jobs []domain.Job) string {
	videos := 0
	var streams []domain.Job
	for _, job := range jobs {
		if job.Kind == domain.JobLive {
			streams = append(streams, job)
		} else {
			videos++
		}
	}
	var lines []string
	if videos > 0 {
		lines = append(lines, b.t(lang, "bot.queued", map[string]string{"count": strconv.Itoa(videos)}))
	}
	switch {
	case len(streams) == 1 && !streams[0].NotBefore.IsZero():
		lines = append(lines, b.t(lang, "bot.queued_scheduled",
			map[string]string{"time": telegramTime(streams[0].NotBefore.Add(streamLeadTime))}))
	case len(streams) > 0:
		lines = append(lines, b.t(lang, "bot.queued_live",
			map[string]string{"count": strconv.Itoa(len(streams))}))
	}
	return strings.Join(lines, "\n")
}

// existingText lists jobs the user may see, with what blocks them.
func (b *Bot) existingText(lang string, jobs []domain.Job) string {
	lines := []string{b.bundle.N(lang, "bot.existing", len(jobs), nil)}
	for i, job := range jobs {
		if i == maxListedLinks {
			lines = append(lines, b.moreText(lang, len(jobs)-i))
			break
		}
		lines = append(lines, b.formatTelegramJob(lang, job))
	}
	return strings.Join(lines, "\n\n")
}

func (b *Bot) moreText(lang string, count int) string {
	return b.t(lang, "bot.and_more", map[string]string{"count": strconv.Itoa(count)})
}

// retryButtons offers Retry for a job that stopped and may run again.
func (b *Bot) retryButtons(lang string, job domain.Job) [][]ports.TelegramButton {
	if job.State != domain.JobBlocked && job.State != domain.JobFailed {
		return nil
	}
	return [][]ports.TelegramButton{{
		{Text: b.t(lang, "bot.button_retry"), CallbackData: retryCallback + job.ID},
	}}
}

// retryJob queues a stopped job of the user again and returns the reply. It
// respects the owner's queue limit.
func (b *Bot) retryJob(ctx context.Context, user User, id, lang string) (string, error) {
	job, err := b.ownedJob(ctx, user, id)
	if err != nil {
		return b.jobMissingText(lang, err)
	}
	args := map[string]string{"id": botText(job.ID), "state": b.stateText(lang, job)}
	switch job.State {
	case domain.JobFailed, domain.JobBlocked, domain.JobCancelled:
	default:
		return b.t(lang, "bot.job_not_retryable", args), nil
	}
	b.queueMu.Lock()
	defer b.queueMu.Unlock()
	// A blocked job already counts as unfinished. Jobs without a bot user, such
	// as those added on the command line, have no limit.
	if job.State != domain.JobBlocked && job.UserID != 0 {
		active, err := b.activeURLs(ctx, job.UserID)
		if err != nil {
			return "", err
		}
		if len(active) >= b.maxQueued {
			return b.queueLimitText(lang), nil
		}
	}
	err = b.store.Retry(ctx, job.ID, b.now())
	if errors.Is(err, domain.ErrJobAlreadyQueued) {
		return b.t(lang, "bot.job_replaced", args), nil
	}
	if err != nil {
		return b.jobMissingText(lang, err)
	}
	return b.t(lang, "bot.job_retried", args), nil
}

// jobMissingText answers for a job that does not exist or belongs to someone
// else, and passes every other error on.
func (b *Bot) jobMissingText(lang string, err error) (string, error) {
	if errors.Is(err, domain.ErrJobNotFound) {
		return b.t(lang, "bot.job_missing"), nil
	}
	return "", err
}

// telegramTime formats a time for a message. Telegram does not tell a bot the
// user's time zone, so the zone is always written out.
func telegramTime(at time.Time) string {
	return at.UTC().Format("2006-01-02 15:04") + " UTC"
}
