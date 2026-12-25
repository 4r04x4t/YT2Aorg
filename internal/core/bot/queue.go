package bot

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// queueShown is how many jobs /queue and /history show.
	queueShown = 20
	// jobPageSize is one page when the jobs before a new one are counted.
	jobPageSize = 100
)

// ownerFilter selects the jobs that user may see.
func ownerFilter(user User) domain.JobFilter {
	if user.Role == RoleAdmin {
		return domain.JobFilter{}
	}
	return domain.JobFilter{UserID: user.ID}
}

// showQueue answers /queue: what runs and what comes next, with the totals, because a
// channel can have thousands of jobs.
func (b *Bot) showQueue(ctx context.Context, user User, chatID int64, lang string) error {
	filter := ownerFilter(user)
	filter.States = app.UnfinishedStates()
	jobs, err := b.store.List(ctx, filter, domain.JobPage{Limit: queueShown, NextFirst: true})
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return b.sendText(ctx, chatID, strings.Join(append(b.uploadHoldNotes(ctx, lang, user), b.t(lang, "bot.jobs_empty")), "\n\n"))
	}
	return b.sendText(ctx, chatID, b.queueText(ctx, lang, user, jobs))
}

// queueText lists the next jobs below what holds all of them up: a problem of the
// server, or the pause of a site. A job does not repeat that reason.
func (b *Bot) queueText(ctx context.Context, lang string, user User, jobs []domain.Job) string {
	pauses := b.pausesFor(ctx, func() ([]string, error) {
		return b.jobs.UnfinishedLinks(ctx, user.actor())
	})
	parts := append(b.uploadHoldNotes(ctx, lang, user), b.holdNotes(ctx, lang, user)...)
	parts = append(parts, b.pauseNotes(lang, pauses)...)
	total := len(jobs)
	if stats, ok := b.countJobs(ctx, ownerFilter(user)); ok {
		totals := b.t(lang, "bot.queue_totals", map[string]string{
			"active":  countTelegramJobs(stats, app.ActiveStates()...),
			"queued":  countTelegramJobs(stats, domain.JobQueued),
			"blocked": countTelegramJobs(stats, domain.JobBlocked),
			"done":    countTelegramJobs(stats, domain.JobDone),
		})
		if stats.ByState[domain.JobNeedsSession] > 0 {
			totals += "\n" + b.t(lang, "bot.queue_login", map[string]string{"count": countTelegramJobs(stats, domain.JobNeedsSession)})
		}
		parts = append(parts, totals)
		total = 0
		for _, state := range app.UnfinishedStates() {
			total += int(stats.ByState[state])
		}
	}
	shown := slices.Clone(jobs)
	for i, job := range shown {
		paused := job.State == domain.JobQueued && app.SitePaused(job) && slices.ContainsFunc(pauses, func(pause domain.SitePause) bool {
			return app.SiteOf(job.URL) == pause.Site && !job.NotBefore.After(pause.Until)
		})
		if paused || app.OnHold(job) {
			shown[i].ErrorKind, shown[i].NotBefore = "", time.Time{}
		}
	}
	parts = append(parts, b.formatTelegramJobs(lang, user.ID, shown))
	if more := total - len(jobs); more > 0 {
		parts = append(parts, b.moreText(lang, more))
	}
	return strings.Join(parts, "\n\n")
}

// holdNotes says that the server has a problem that all videos wait for. Only the
// first of them knows it, and it may be the job of another user.
func (b *Bot) holdNotes(ctx context.Context, lang string, user User) []string {
	if refused, err := app.SpamHoldOf(ctx, b.store); err == nil && refused != "" {
		if user.Role != RoleAdmin {
			return []string{b.t(lang, "bot.spam_hold_user")}
		}
		return []string{b.t(lang, "bot.spam_hold", map[string]string{"name": botURL(refused)})}
	}
	next, err := b.store.List(ctx, domain.JobFilter{States: []domain.JobState{domain.JobQueued}},
		domain.JobPage{Limit: queueShown, NextFirst: true})
	if err != nil {
		return nil
	}
	if held := slices.IndexFunc(next, func(job domain.Job) bool {
		return app.OnHold(job) && job.ErrorKind != app.UploadsHeldKind // uploadHoldNotes tells about that
	}); held >= 0 {
		return []string{b.t(lang, "bot.queue_hold", b.holdArgs(lang, next[held]))}
	}
	return nil
}

// countJobs returns totals; ok is false when they are not known.
func (b *Bot) countJobs(ctx context.Context, filter domain.JobFilter) (stats domain.JobStats, ok bool) {
	counter, ok := b.store.(ports.JobCounter)
	if !ok {
		return domain.JobStats{}, false
	}
	stats, err := counter.CountJobs(ctx, filter)
	return stats, err == nil
}

// aheadText tells how many videos come before the first of the new jobs. Streams have
// workers of their own.
func (b *Bot) aheadText(ctx context.Context, lang string, queued []domain.Job) string {
	first := slices.IndexFunc(queued, func(job domain.Job) bool { return job.Kind != domain.JobLive })
	if first < 0 {
		return ""
	}
	ahead := 0
	filter := domain.JobFilter{States: append(app.ActiveStates(), domain.JobQueued)}
	for offset := 0; ; offset += jobPageSize {
		jobs, err := b.store.List(ctx, filter, domain.JobPage{Limit: jobPageSize, Offset: offset, NextFirst: true})
		if err != nil {
			return "" // it is only a remark
		}
		for _, job := range jobs {
			switch {
			case job.ID == queued[first].ID && ahead > 0:
				return b.bundle.N(lang, "bot.queued_ahead", ahead, map[string]string{"count": strconv.Itoa(ahead)})
			case job.ID == queued[first].ID:
				return ""
			case job.Kind != domain.JobLive:
				ahead++
			}
		}
		if len(jobs) < jobPageSize {
			return ""
		}
	}
}
