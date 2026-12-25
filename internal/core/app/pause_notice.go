package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// pauseRetry is how long a chat that could not be told about a pause has to wait
// for the next try.
const pauseRetry = time.Minute

// pauseHelp is what an administrator reads in the log about a pause.
const pauseHelp = "the jobs continue by themselves; if this happens often, save a login for the site with " +
	"`yt2aorg sessions add cookies.txt --site <site>`, or raise rate_limit.sleep_min and sleep_max in config.yaml"

// PauseHelp is pauseHelp for the log of a server that starts during a pause.
func PauseHelp() string { return pauseHelp }

// PauseNotices tells the users of waiting jobs that a site is paused after a bot
// check, and that their jobs go on: once per chat, not once per job. The
// dispatchers and the observer of a process share one instance. The end of a
// pause is told even when the server was restarted in between. A nil
// PauseNotices tells nothing.
type PauseNotices struct {
	Jobs ports.JobStore
	// Notifier is nil when there is no chat; the log says it in any case.
	Notifier ports.PauseNotifier
	Logger   *slog.Logger
	Now      func() time.Time

	mu    sync.Mutex
	sites map[string]*pauseNotice
}

// pauseNotice is a pause that began while this process runs.
type pauseNotice struct {
	until time.Time
	told  map[int64]bool // by chat
	// retryAt is when the chats that could not be told are tried again; it is
	// zero when there are none.
	retryAt time.Time
}

// SiteOf returns the name under which the site of a link is paused.
func SiteOf(url string) string { return siteKey(url) }

// paused tells everybody whose jobs wait for site that it is not contacted
// before until. A second worker that meets the same pause adds nothing, unless
// its pause is longer.
func (p *PauseNotices) paused(ctx context.Context, site string, until time.Time) {
	if p == nil {
		return
	}
	ctx, cancel := outcomeContext(ctx)
	defer cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	if known := p.sites[site]; known != nil && !until.After(known.until) {
		return
	}
	if p.sites == nil {
		p.sites = make(map[string]*pauseNotice)
	}
	notice := &pauseNotice{until: until}
	p.sites[site] = notice
	waiting := p.tell(ctx, site, notice)
	p.log(slog.LevelWarn, "queue paused: the site asked for a bot check or for fewer requests", "site", site,
		"until", until.UTC().Format(time.RFC3339), "waiting_jobs", waiting, "help", pauseHelp)
}

// remind is called when a job is put back because site is paused. It tries the
// chats again that could not be told.
func (p *PauseNotices) remind(ctx context.Context, site string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if notice := p.sites[site]; notice != nil && !notice.retryAt.IsZero() && !p.now().Before(notice.retryAt) {
		p.tell(ctx, site, notice)
	}
}

// tell informs the chats that do not know yet and returns the number of jobs
// that wait for site, those without a chat included. p.mu must be held.
func (p *PauseNotices) tell(ctx context.Context, site string, notice *pauseNotice) (waiting int) {
	jobs, err := queuedJobs(ctx, p.Jobs, func(job domain.Job) bool {
		return siteKey(job.URL) == site && !job.NotBefore.After(notice.until)
	})
	if err != nil {
		p.log(slog.LevelWarn, "cannot find the users of a paused site", "site", site, "error_type", fmt.Sprintf("%T", err))
	}
	notice.retryAt = time.Time{}
	if notice.told == nil {
		notice.told = make(map[int64]bool)
	}
	for _, pause := range pausesByChat(jobs, domain.SitePause{Site: site, Until: notice.until}) {
		if p.Notifier == nil || notice.told[pause.ChatID] {
			continue
		}
		if err := p.Notifier.QueuePaused(ctx, pause); err != nil {
			p.failed("pause", site, err)
			notice.retryAt = p.now().Add(pauseRetry)
			continue
		}
		notice.told[pause.ChatID] = true
	}
	if store, ok := p.Jobs.(ports.PauseMarkStore); ok && p.Notifier != nil && err == nil && notice.retryAt.IsZero() {
		if err := store.MarkPauseTold(ctx, site); err != nil {
			p.log(slog.LevelWarn, "cannot note that a pause was told", "site", site, "error_type", fmt.Sprintf("%T", err))
		}
	}
	return len(jobs)
}

// Run tells the users about the pauses that began before this process, when nobody has
// told them yet: an older version did not, or the server stopped too early. It returns
// when everybody knows.
func (p *PauseNotices) Run(ctx context.Context) error {
	if p == nil || p.Notifier == nil {
		return nil
	}
	for p.tellRunning(ctx) {
		timer := time.NewTimer(pauseRetry)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
	return nil
}

// tellRunning is one round of Run. pending is true while a chat could not be told.
func (p *PauseNotices) tellRunning(ctx context.Context) (pending bool) {
	store, ok := p.Jobs.(interface {
		ports.SitePauseStore
		ports.PauseMarkStore
	})
	if !ok {
		return false
	}
	pauses, err := store.SitePauses(ctx)
	if err != nil {
		p.log(slog.LevelWarn, "cannot read which sites are paused", "error_type", fmt.Sprintf("%T", err))
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, pause := range pauses {
		notice := p.sites[pause.Site]
		if notice == nil {
			if told, err := store.PauseTold(ctx, pause.Site); err == nil && told {
				continue
			}
			if p.sites == nil {
				p.sites = make(map[string]*pauseNotice)
			}
			notice = &pauseNotice{until: pause.Until}
			p.sites[pause.Site] = notice
			p.tell(ctx, pause.Site, notice)
		} else if !notice.retryAt.IsZero() && !p.now().Before(notice.retryAt) {
			p.tell(ctx, pause.Site, notice)
		}
		pending = pending || !notice.retryAt.IsZero()
	}
	return pending
}

// resumed is called when a video of site got past the first check. When that is
// the first one after a pause, everybody whose jobs waited is told that they go
// on. The time alone proves nothing: the site may ask for the next bot check.
func (p *PauseNotices) resumed(ctx context.Context, site string) {
	if p == nil {
		return
	}
	store, ok := p.Jobs.(ports.SitePauseStore)
	if !ok {
		return
	}
	pause, ended, err := store.EndSitePause(ctx, site)
	if err != nil {
		p.log(slog.LevelWarn, "cannot end the pause of a site", "site", site, "error_type", fmt.Sprintf("%T", err))
	}
	if !ended {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.sites, site)
	now := p.now()
	jobs, err := listJobs(ctx, p.Jobs, unfinishedJobStates(), func(job domain.Job) bool {
		return siteKey(job.URL) == site && !job.NotBefore.After(now) && job.CreatedAt.Before(pause.Until)
	})
	if err != nil {
		p.log(slog.LevelWarn, "cannot find the users of a paused site", "site", site, "error_type", fmt.Sprintf("%T", err))
	}
	p.log(slog.LevelInfo, "queue goes on after a pause", "site", site, "waiting_jobs", len(jobs))
	for _, chat := range pausesByChat(jobs, pause) {
		if p.Notifier == nil {
			return
		}
		if err := p.Notifier.QueueResumed(ctx, chat); err != nil {
			p.failed("end of a pause", site, err)
		}
	}
}

// forget is called when somebody ended the pause of site before its time. The next one
// may be shorter than what was left of it, and has to be told all the same.
func (p *PauseNotices) forget(site string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.sites, site)
}

func unfinishedJobStates() []domain.JobState {
	return []domain.JobState{
		domain.JobQueued, domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying,
	}
}

// pausesByChat describes a pause for every chat that has one of the jobs. Jobs
// from the command line have none.
func pausesByChat(jobs []domain.Job, pause domain.SitePause) []domain.QueuePause {
	chats := make(map[int64]domain.QueuePause)
	for _, job := range jobs {
		if job.ChatID == 0 {
			continue
		}
		chat, known := chats[job.ChatID]
		if !known {
			chat = domain.QueuePause{SitePause: pause, UserID: job.UserID, ChatID: job.ChatID}
		}
		chat.Jobs++
		chats[job.ChatID] = chat
	}
	found := make([]domain.QueuePause, 0, len(chats))
	for _, chat := range chats {
		found = append(found, chat)
	}
	slices.SortFunc(found, func(a, b domain.QueuePause) int { return cmp.Compare(a.ChatID, b.ChatID) })
	return found
}

// failed logs a message that did not reach a chat. The text of the error may
// hold the token of the bot.
func (p *PauseNotices) failed(what, site string, err error) {
	if !errors.Is(err, context.Canceled) {
		p.log(slog.LevelWarn, "a chat could not be told about the "+what, "site", site, "error_type", fmt.Sprintf("%T", err))
	}
}

func (p *PauseNotices) log(level slog.Level, message string, args ...any) {
	if p.Logger != nil {
		p.Logger.Log(context.Background(), level, message, args...)
	}
}

func (p *PauseNotices) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}
