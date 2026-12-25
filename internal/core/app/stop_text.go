package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// StopText explains why something stands still. All three parts are always there.
type StopText struct {
	// Cause says in plain words what happened, Action what the user can do, and Next
	// when it goes on by itself, or that it does not.
	Cause, Action, Next string
}

// SitePaused reports a job whose site is left alone, because it asked for a bot
// check or for fewer requests.
func SitePaused(job domain.Job) bool { return pausesSite(job.ErrorKind) }

func pausesSite(kind string) bool { return kind == pausedKind || kind == rateLimitedKind }

// ArchiveWait returns until when a running job waits for the overloaded archive.org
// in the middle of its upload.
func ArchiveWait(job domain.Job, now time.Time) (until time.Time, waits bool) {
	until = job.Options.ArchiveBusyUntil
	return until, job.State == domain.JobUploading && until.After(now)
}

func waitsForArchive(job domain.Job, now time.Time) bool {
	_, waits := ArchiveWait(job, now)
	return waits
}

// EarliestTry returns when a video that met err may be tried again, or for a stream when it
// begins; known is false when err does not tell.
func EarliestTry(err error) (at time.Time, known bool) {
	var (
		dataCap *dataCapRetryError
		login   *domain.SessionNeededError
		stream  *domain.StreamNotStartedError
		site    *SitePausedError
		pending *UploadPendingError
	)
	switch {
	case errors.As(err, &dataCap):
		at = dataCap.retryAt
	case errors.As(err, &login):
		at = login.RestsUntil
	case errors.As(err, &stream):
		at = stream.StartsAt
	case errors.As(err, &site):
		at = site.Until
	case errors.As(err, &pending):
		at = pending.RetryAt
	}
	return at, !at.IsZero()
}

// inWords explains job for the log.
func (d *Dispatcher) inWords(job domain.Job) []any {
	if d.Explain == nil {
		return nil
	}
	text := d.Explain(job, d.now())
	return []any{"reason", text.Cause, "help", text.Action, "goes_on", text.Next}
}

// recordArchiveWait notes that the upload of job waits for the archive, so that
// every interface can say so. The log has a line of its own for each wait.
func (d *Dispatcher) recordArchiveWait(ctx context.Context, job *domain.Job, wait time.Duration) error {
	job.State = domain.JobUploading
	job.Options.ArchiveBusyUntil = d.now().Add(wait)
	err := d.saveProgress(ctx, *job)
	if d.Notifier != nil {
		if tellErr := d.Notifier.Progress(ctx, job); tellErr != nil {
			d.logNotificationError(job.ID, tellErr)
		}
	}
	return err
}

// archiveBusy reports a wait of the upload of res.
func (a *Archiver) archiveBusy(opts Options, res *Result, wait time.Duration) {
	a.announce(opts, Event{
		Kind: EventArchiveBusy, URL: res.URL, Identifier: res.Identifier, Title: res.Title,
		Position: opts.position, Of: opts.of, Wait: wait,
	})
}

// tellWaits returns ctx for an upload of the recording whose waits are reported.
func (r *liveRun) tellWaits(ctx context.Context) context.Context {
	return ports.WithArchiveWait(ctx, func(wait time.Duration) {
		if r.OnEvent != nil {
			r.OnEvent(Event{
				Kind: EventArchiveBusy, URL: r.result.URL, Identifier: r.result.Identifier, Title: r.result.Title, Wait: wait,
			})
		}
	})
}

// spamLook is how often an idle queue looks whether a spam verdict holds it.
const spamLook = 30 * time.Second

// SpamHoldOf returns the job, or else the item, whose refusal by the spam check of
// archive.org keeps every job of store from starting, or "".
func SpamHoldOf(ctx context.Context, store any) (string, error) {
	outlooks, ok := store.(interface {
		Outlook(ctx context.Context) (domain.QueueOutlook, error)
	})
	if !ok {
		return "", nil
	}
	outlook, err := outlooks.Outlook(ctx)
	return outlook.SpamHold, err
}

// spamWatch remembers what the log has said about the hold.
type spamWatch struct {
	mu   sync.Mutex
	next time.Time
	held string
}

// watchSpamHold tells the log when a spam verdict holds the whole queue, also one of
// another command, and when that is over. Nothing else would say why no job starts.
func (d *Dispatcher) watchSpamHold(ctx context.Context) {
	watch, now := &d.queueHold().spam, d.now()
	watch.mu.Lock()
	defer watch.mu.Unlock()
	if d.Logger == nil || now.Before(watch.next) {
		return
	}
	watch.next = now.Add(spamLook)
	held, err := SpamHoldOf(ctx, d.Store)
	if err != nil || held == watch.held {
		return
	}
	watch.held = held
	defer d.queueHold().changed(true)
	if held == "" {
		d.Logger.Info("the queue goes on: the refusal by the spam check of archive.org is settled")
		return
	}
	args := []any{"problem", ArchiveSpamKind, "refused", held}
	args = append(args, d.inWords(domain.Job{ID: held, State: domain.JobBlocked, ErrorKind: ArchiveSpamKind})...)
	d.Logger.Error("the queue is on hold: no job starts", args...)
}
