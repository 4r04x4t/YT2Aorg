package app

import (
	"context"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	defaultCollect       = 250 * time.Millisecond
	defaultProgressEvery = time.Second
	// uploadWindow is the time over which the speed of an upload is measured.
	uploadWindow = 10 * time.Second
	// maxTitles bounds the titles of runs whose end nobody reported.
	maxTitles = 1000
)

// Topics name lists that changed as a whole.
const (
	TopicOverview = "overview"
	TopicChannels = "channels"
)

// JobProgress is the latest progress of a running job.
type JobProgress struct {
	ports.TransferProgress
	UpdatedAt time.Time
}

// HubUpdate is what changed since the last look of a subscriber. The IDs say
// nothing about who may see them; the subscriber has to ask the desks.
type HubUpdate struct {
	Jobs            map[string]bool
	Progress        map[string]JobProgress
	Previews        map[string]bool
	ChannelRequests map[string]bool
	Topics          map[string]bool
	// Server reports a change of the setup, a hold or the busy workers.
	Server bool
}

func (u HubUpdate) empty() bool {
	return len(u.Jobs)+len(u.Progress)+len(u.Previews)+len(u.ChannelRequests)+len(u.Topics) == 0 && !u.Server
}

// ProgressHub knows the latest progress of every running job and tells
// subscribers what changed. It never waits for a subscriber: a slow one finds
// everything that happened meanwhile in one update.
type ProgressHub struct {
	Now func() time.Time

	mu          sync.Mutex
	running     map[string]*runProgress
	titles      map[string]string
	subscribers map[*HubSubscription]bool
}

// runProgress is one run of a job.
type runProgress struct {
	latest *JobProgress
	// samples measure the speed of an upload.
	samples []speedSample
}

type speedSample struct {
	at   time.Time
	done int64
}

// Changed tells the subscribers that a job was created, changed or deleted.
func (h *ProgressHub) Changed(jobID string) {
	h.publish(func(u *HubUpdate) { mark(&u.Jobs, jobID) })
}

// ServerChanged tells the subscribers that the state of the server changed.
func (h *ProgressHub) ServerChanged() { h.publish(func(u *HubUpdate) { u.Server = true }) }

// Refresh tells the subscribers to load a list again.
func (h *ProgressHub) Refresh(topic string) {
	h.publish(func(u *HubUpdate) { mark(&u.Topics, topic) })
}

// PreviewChanged tells the subscribers about a preview of the board.
func (h *ProgressHub) PreviewChanged(id string) {
	h.publish(func(u *HubUpdate) { mark(&u.Previews, id) })
}

// ChannelRequestChanged tells the subscribers about an addition of a channel.
func (h *ProgressHub) ChannelRequestChanged(id string) {
	h.publish(func(u *HubUpdate) { mark(&u.ChannelRequests, id) })
}

// Progress returns the latest progress of a job, or nil.
func (h *ProgressHub) Progress(jobID string) *JobProgress {
	h.mu.Lock()
	defer h.mu.Unlock()
	run := h.running[jobID]
	if run == nil || run.latest == nil {
		return nil
	}
	latest := *run.latest
	return &latest
}

// Title returns the title that a running job learned about its video, or "".
func (h *ProgressHub) Title(jobID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.titles[jobID]
}

// Forget drops the title of a job that ended.
func (h *ProgressHub) Forget(jobID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.titles, jobID)
}

// Runner returns a factory whose runners report their progress to the hub. A
// dispatcher hands its event function over twice: to the factory, for streams,
// and as an option of the run, for videos. Both have to be watched.
func (h *ProgressHub) Runner(next JobRunnerFactory) JobRunnerFactory {
	return func(ctx context.Context, job domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
		runner, err := next(ctx, job, h.watch(job.ID, onEvent))
		if err != nil || runner == nil {
			return nil, err
		}
		return &hubRunner{hub: h, jobID: job.ID, next: runner}, nil
	}
}

type hubRunner struct {
	hub   *ProgressHub
	jobID string
	next  ArchiveJobRunner
}

// ArchiveMany implements ArchiveJobRunner.
func (r *hubRunner) ArchiveMany(ctx context.Context, urls []string, options Options) (Report, error) {
	r.hub.begin(r.jobID)
	defer r.hub.end(r.jobID)
	ctx = ports.WithProgress(ctx, func(p ports.TransferProgress) { r.hub.report(r.jobID, p) })
	if options.OnEvent != nil {
		options.OnEvent = r.hub.watch(r.jobID, options.OnEvent)
	}
	return r.next.ArchiveMany(ctx, urls, options)
}

// Settled implements archiveFirst for a runner that does.
func (r *hubRunner) Settled(ctx context.Context, url string, options Options) (Report, bool) {
	first, ok := r.next.(archiveFirst)
	if !ok {
		return Report{}, false
	}
	if options.OnEvent != nil {
		options.OnEvent = r.hub.watch(r.jobID, options.OnEvent)
	}
	return first.Settled(ctx, url, options)
}

// OutcomeStored implements outcomeKeeper for a runner that does.
func (r *hubRunner) OutcomeStored(ctx context.Context) {
	if keeper, ok := r.next.(outcomeKeeper); ok {
		keeper.OutcomeStored(ctx)
	}
}

// watch learns the title from the events of a run and forgets the progress of a
// step that ended.
func (h *ProgressHub) watch(jobID string, next func(Event)) func(Event) {
	return func(event Event) {
		h.mu.Lock()
		if title := CleanTitle(event.Title); title != "" && (h.titles[jobID] != "" || len(h.titles) < maxTitles) {
			if h.titles == nil {
				h.titles = make(map[string]string)
			}
			h.titles[jobID] = title
		}
		if run := h.running[jobID]; run != nil {
			run.latest, run.samples = nil, nil
		}
		h.mu.Unlock()
		if next != nil {
			next(event)
		}
	}
}

func (h *ProgressHub) begin(jobID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running == nil {
		h.running = make(map[string]*runProgress)
	}
	h.running[jobID] = &runProgress{}
}

func (h *ProgressHub) end(jobID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.running, jobID)
}

func (h *ProgressHub) report(jobID string, progress ports.TransferProgress) {
	now := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	run := h.running[jobID]
	if run == nil {
		return // a late report of a run that ended
	}
	if progress.Step == ports.StepUpload && progress.BytesPerSecond == 0 {
		run.measure(&progress, now)
	}
	run.latest = &JobProgress{TransferProgress: progress, UpdatedAt: now}
	for subscriber := range h.subscribers {
		if subscriber.pending.Progress == nil {
			subscriber.pending.Progress = make(map[string]JobProgress)
		}
		subscriber.pending.Progress[jobID] = *run.latest
		subscriber.wake()
	}
}

// measure computes the speed over the last seconds. Another file, or a new
// attempt, starts again.
func (r *runProgress) measure(progress *ports.TransferProgress, now time.Time) {
	if r.latest != nil && (r.latest.File != progress.File || progress.Done < r.latest.Done) {
		r.samples = nil
	}
	first := 0
	for first < len(r.samples) && now.Sub(r.samples[first].at) > uploadWindow {
		first++
	}
	r.samples = append(r.samples[:0], r.samples[first:]...)
	if last := len(r.samples) - 1; last < 1 || now.Sub(r.samples[last].at) >= uploadWindow/100 {
		r.samples = append(r.samples, speedSample{at: now, done: progress.Done})
	}
	oldest := r.samples[0]
	seconds, bytes := now.Sub(oldest.at).Seconds(), progress.Done-oldest.done
	if seconds <= 0 || bytes <= 0 {
		return
	}
	progress.BytesPerSecond = float64(bytes) / seconds
	if left := progress.Total - progress.Done; progress.Total > 0 && left >= 0 {
		progress.Left = time.Duration(float64(left) / progress.BytesPerSecond * float64(time.Second))
	}
}

func (h *ProgressHub) publish(change func(*HubUpdate)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for subscriber := range h.subscribers {
		change(&subscriber.pending)
		subscriber.wake()
	}
}

func (h *ProgressHub) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

func mark(set *map[string]bool, id string) {
	if *set == nil {
		*set = make(map[string]bool)
	}
	(*set)[id] = true
}

// HubSubscription collects what one subscriber has not seen yet.
type HubSubscription struct {
	// Collect is how long changes are gathered before Next returns them, and
	// ProgressEvery the shortest time between two reports of progress.
	Collect, ProgressEvery time.Duration

	hub          *ProgressHub
	signal       chan struct{}
	pending      HubUpdate // guarded by hub.mu
	lastProgress time.Time
}

// Subscribe starts to collect changes. Close must be called at the end.
func (h *ProgressHub) Subscribe() *HubSubscription {
	h.mu.Lock()
	defer h.mu.Unlock()
	subscriber := &HubSubscription{
		Collect: defaultCollect, ProgressEvery: defaultProgressEvery, hub: h, signal: make(chan struct{}, 1),
	}
	if h.subscribers == nil {
		h.subscribers = make(map[*HubSubscription]bool)
	}
	h.subscribers[subscriber] = true
	return subscriber
}

// Close ends the subscription.
func (s *HubSubscription) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	delete(s.hub.subscribers, s)
}

// wake never blocks: one signal is enough for everything that is pending.
func (s *HubSubscription) wake() {
	select {
	case s.signal <- struct{}{}:
	default:
	}
}

// Next waits for changes and returns them. The error is that of ctx.
func (s *HubSubscription) Next(ctx context.Context) (HubUpdate, error) {
	for {
		select {
		case <-ctx.Done():
			return HubUpdate{}, ctx.Err()
		case <-s.signal:
		}
		if err := sleep(ctx, s.Collect); err != nil {
			return HubUpdate{}, err
		}
		update, wait := s.take(time.Now())
		if !update.empty() {
			return update, nil
		}
		// Only progress is waiting, and the last one was a moment ago.
		if err := sleep(ctx, wait); err != nil {
			return HubUpdate{}, err
		}
	}
}

// take returns the pending changes. Progress that is not due yet stays pending
// and wait tells how long.
func (s *HubSubscription) take(now time.Time) (update HubUpdate, wait time.Duration) {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	update, s.pending = s.pending, HubUpdate{}
	if len(update.Progress) == 0 {
		return update, 0
	}
	if wait = s.ProgressEvery - now.Sub(s.lastProgress); wait > 0 {
		s.pending.Progress, update.Progress = update.Progress, nil
		s.wake()
		return update, wait
	}
	s.lastProgress = now
	return update, 0
}

func sleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
