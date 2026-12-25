package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// Error kinds of a job that waits until the server is repaired, see OnHold.
	archiveKeysKind = "archive_keys"
	cookiesFileKind = "cookies_file"
	diskFullKind    = "disk_full"

	// archiveKeysPause is long because new keys end the hold at once in the web
	// interface, and by a restart without it. A cookies file works again as soon as
	// it is back, and so does a disk with free space.
	archiveKeysPause = 15 * time.Minute
	cookiesFilePause = time.Minute
	diskFullPause    = time.Minute
	// toldWait is the shortest wait that is worth a message in the chat.
	toldWait = time.Minute
)

// serverProblem is a problem of the server that every video meets, not one of
// the video it was found with.
type serverProblem struct {
	kind  string
	pause time.Duration
	// solved is the step that a video only reaches without the problem. Keys
	// that pass the check before the download may still be refused by the upload.
	solved EventKind
	// repair tells the administrator what to do.
	repair string
}

func serverProblemOf(err error) (serverProblem, bool) {
	switch {
	case errors.Is(err, domain.ErrArchiveKeys):
		return serverProblem{kind: archiveKeysKind, pause: archiveKeysPause, solved: EventVerifying,
			repair: "archive.org rejected the access keys: enter new ones in the web interface or run `yt2aorg setup`;" +
				" without the web interface, restart the server afterwards"}, true
	case errors.Is(err, domain.ErrCookiesFile):
		return serverProblem{kind: cookiesFileKind, pause: cookiesFilePause, solved: EventDownloading,
			repair: "put the cookies file back, or correct `cookies` in config.yaml and restart the server"}, true
	case errors.Is(err, domain.ErrDiskFull):
		return serverProblem{kind: diskFullKind, pause: diskFullPause, solved: EventDownloading,
			repair: "free disk space; or set work_dir to a larger disk, or lower reserve in config.yaml, and restart the server"}, true
	case errors.Is(err, domain.ErrRouteDown):
		return serverProblem{kind: routeDownKind, pause: routeDownPause, solved: EventDownloading,
			repair: "see `yt2aorg routes`: repair a route, switch one on, or add another one to routes.order in config.yaml and restart the server"}, true
	}
	return serverProblem{}, false
}

// OnHold reports a queued job that waits until the server is repaired, or until the owner
// decides about a refused upload. It has no
// time to name: it goes on when the problem is solved, and so does the whole queue.
func OnHold(job domain.Job) bool {
	return job.State == domain.JobQueued && holdsQueue(job.ErrorKind)
}

func holdsQueue(kind string) bool {
	return kind == archiveKeysKind || kind == cookiesFileKind || kind == diskFullKind ||
		kind == UploadsHeldKind || kind == routeDownKind
}

// QueueHold keeps the video jobs of one process in the queue while the server
// has a problem that all of them would meet. After a pause one worker tries
// again and the others wait for its answer, or for another pause when its video
// takes longer, so that the problem does not walk through the whole queue. The
// dispatchers share one instance. The zero value is ready to use.
type QueueHold struct {
	// OnChange, when set, is called when the queue is held or goes on. It must be set
	// before the dispatchers run.
	OnChange func()

	mu      sync.Mutex
	problem serverProblem // kind is empty while the queue is open
	until   time.Time
	try     int // number of the try that is under way, 0 when there is none
	tries   int
	// refused are the collections in which archive.org takes no new item, and when one
	// video may try again. reviewed means that the videos which wait for them were looked
	// at since the last change, see mayReview.
	refused  map[string]time.Time
	reviewed bool
	// worked are the collections whose last answer was that they took a video.
	worked map[string]bool

	spam spamWatch
}

// place holds the queue. It returns true when it was not held for this problem
// yet.
func (h *QueueHold) place(problem serverProblem, now time.Time) bool {
	h.mu.Lock()
	first := h.problem.kind != problem.kind
	h.problem, h.until, h.try = problem, now.Add(problem.pause), 0
	h.mu.Unlock()
	h.changed(first)
	return first
}

func (h *QueueHold) changed(really bool) {
	if really && h.OnChange != nil {
		h.OnChange()
	}
}

// enter reports whether a video may start now. During a hold, only one caller
// may after each pause; it gets the number of its try, which it must pass to
// leave.
func (h *QueueHold) enter(now time.Time) (try int, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.problem.kind == "":
		return 0, true
	case now.Before(h.until):
		return 0, false
	}
	h.tries++
	h.try, h.until = h.tries, now.Add(h.problem.pause)
	return h.try, true
}

// leave ends a try. When it neither met the problem again nor got past it, the
// next one may start at once.
func (h *QueueHold) leave(try int, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if try != 0 && h.try == try {
		h.try, h.until = 0, now
	}
}

// reached opens the queue when a video that gets to step proves that the problem
// is solved. It returns true when the queue was held until now.
func (h *QueueHold) reached(step EventKind) bool {
	h.mu.Lock()
	solved := h.problem.kind != "" && h.problem.solved == step
	if solved {
		h.problem, h.try = serverProblem{}, 0
	}
	h.mu.Unlock()
	h.changed(solved)
	return solved
}

// Lift implements QueueHoldControl: the problem was repaired, for example with new
// keys. If it was not, the next video holds the queue again.
func (h *QueueHold) Lift() {
	h.mu.Lock()
	held := h.problem.kind != ""
	h.problem, h.try = serverProblem{}, 0
	h.refused, h.worked, h.reviewed = nil, nil, false // new keys can belong to another account
	h.mu.Unlock()
	h.changed(held)
}

// State implements QueueHoldControl. It is the error kind of the problem that holds
// the queue, or "" while it is open.
func (h *QueueHold) State() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.problem.kind
}

var _ QueueHoldControl = (*QueueHold)(nil)

// waitsFor reports whether the queue is held because of the problem kind.
func (h *QueueHold) waitsFor(kind string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.problem.kind == kind
}

// queueHold returns the shared hold, or one of this dispatcher alone.
func (d *Dispatcher) queueHold() *QueueHold {
	if d.Hold != nil {
		return d.Hold
	}
	return &d.ownHold
}

// admit returns the jobs this dispatcher may take now, those that come first at the
// front; there are none when filters is empty. Streams run also during a hold: what is
// not recorded now is lost, and a recording can be uploaded later. So do videos that
// are on the disk already when the disk is full or no route works. The job store applies the hold of a
// spam verdict.
func (d *Dispatcher) admit() (filters []ports.LeaseFilter, try int) {
	if len(d.Kinds) > 0 && !slices.Contains(d.Kinds, domain.JobVideo) {
		return []ports.LeaseFilter{{Kinds: d.Kinds, Unrecorded: d.LeavesRecorded}}, 0
	}
	if d.TakesRecorded {
		filters = append(filters, ports.LeaseFilter{Recorded: true})
	}
	if try, ok := d.queueHold().enter(d.now()); ok {
		return append(filters, ports.LeaseFilter{Kinds: d.Kinds}), try
	}
	if d.Downloaded != nil && (d.queueHold().waitsFor(diskFullKind) || d.queueHold().waitsFor(routeDownKind)) {
		if ready := d.Downloaded(); len(ready) > 0 {
			filters = append(filters, ports.LeaseFilter{Kinds: d.Kinds, Only: ready})
		}
	}
	if len(d.Kinds) == 0 || slices.Contains(d.Kinds, domain.JobLive) {
		filters = append(filters, ports.LeaseFilter{Kinds: []domain.JobKind{domain.JobLive}})
	}
	return filters, 0
}

// hold puts a job that met problem back into the queue without using up an
// attempt. A video keeps its place, so the same job tries again and no other
// one is bothered.
func (d *Dispatcher) hold(ctx context.Context, job domain.Job, problem serverProblem) error {
	first := d.queueHold().place(problem, d.now())
	if first && d.Logger != nil {
		args := []any{"job_id", job.ID, "problem", problem.kind, "repair", problem.repair, "retry_every", problem.pause.String()}
		held := job
		held.State = domain.JobQueued
		d.Logger.Error("the video queue is on hold", append(args, d.inWords(held)...)...)
	}
	notBefore := job.NotBefore
	if job.Kind == domain.JobLive {
		notBefore = d.now().Add(problem.pause)
	}
	ctx, cancel := outcomeContext(ctx)
	defer cancel()
	if d.Notifier != nil && job.MessageID == 0 {
		// A job that stopped before its first step has no message yet, and later the
		// number of a new one could not be stored.
		_ = d.recordProgress(ctx, &job, Event{Kind: EventChecking, URL: job.URL})
	}
	if err := d.putBack(ctx, job, notBefore); err != nil {
		return err
	}
	d.tellWaiting(ctx, job, notBefore)
	return nil
}

// endHold opens the queue again when job got to a step that the problem of the
// server prevents. Only videos count: a recording may announce a step before it
// needs the keys or the cookies file.
func (d *Dispatcher) endHold(job domain.Job, step EventKind) {
	if job.Kind != domain.JobLive && d.queueHold().reached(step) && d.Logger != nil {
		d.Logger.Info("the video queue goes on", "job_id", job.ID)
	}
}

// tellLongWait is tellWaiting for a wait that is long enough to wonder about.
func (d *Dispatcher) tellLongWait(ctx context.Context, job domain.Job, notBefore time.Time) {
	if notBefore.Sub(d.now()) >= toldWait {
		d.tellWaiting(ctx, job, notBefore)
	}
}

// tellWaiting makes the job's message say that it waits and why. Without a
// message there is nothing to change, and the ID of a new one could not be
// stored any more.
func (d *Dispatcher) tellWaiting(ctx context.Context, job domain.Job, notBefore time.Time) {
	if d.Notifier == nil || job.MessageID == 0 {
		return
	}
	job.State, job.NotBefore = domain.JobQueued, notBefore
	if err := d.Notifier.Progress(ctx, &job); err != nil {
		d.logNotificationError(job.ID, err)
	}
}
