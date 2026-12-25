package app

import (
	"context"
	"slices"
	"sync"
	"time"
)

const defaultReadinessEvery = 15 * time.Second

// Parts a server needs.
const (
	PartArchiveKeys = "archive_keys"
	PartYtDlp       = "ytdlp"
	PartDeno        = "deno"
	PartFFmpeg      = "ffmpeg"
	PartWorkDir     = "work_dir"
	PartCookiesFile = "cookies_file"
)

// ReadinessItem is one part the server needs.
type ReadinessItem struct {
	// ID is one of the Part constants.
	ID string
	OK bool
	// Required parts pause the queue while they are missing; the others are only
	// recommended.
	Required bool
	// Detail is a version, a path or what is wrong; never a secret.
	Detail string
	// Free is the free space of a folder in bytes; 0 when there is none to tell.
	Free int64
	// Commands repair the part on this server, ready to copy.
	Commands []string
}

// ReadinessReport is the answer to one check of all parts.
type ReadinessReport struct {
	// Ready reports that every required part is there.
	Ready     bool
	CheckedAt time.Time
	Items     []ReadinessItem
}

// Missing returns the IDs of the required parts that are not there.
func (r ReadinessReport) Missing() []string {
	var missing []string
	for _, item := range r.Items {
		if item.Required && !item.OK {
			missing = append(missing, item.ID)
		}
	}
	return missing
}

// Item returns one part of the report.
func (r ReadinessReport) Item(id string) ReadinessItem {
	for _, item := range r.Items {
		if item.ID == id {
			return item
		}
	}
	return ReadinessItem{ID: id}
}

// Readiness watches what the server needs to work. It is the gate of the
// workers: the gate opens once, when nothing required is missing any more, and
// stays open. Later problems stop single jobs or hold the queue; here they are
// watched until they are repaired, because links cannot be looked up without
// yt-dlp.
type Readiness struct {
	// Check looks at every part. It may take over the parts in known, which were
	// fine at the last look, without running their programs again.
	Check func(ctx context.Context, known map[string]ReadinessItem) []ReadinessItem
	// Every is the pause between two looks while something required is missing.
	Every time.Duration
	// OnChange, when set, is called when a part appeared or disappeared, and when
	// the gate opens.
	OnChange func(ReadinessReport)
	Now      func() time.Time

	// checking lets one check run at a time.
	checking chan struct{}
	once     sync.Once
	open     chan struct{}
	// lacking wakes Run when a report misses something.
	lacking chan struct{}

	mu     sync.Mutex
	report ReadinessReport
	opened bool
}

func (r *Readiness) prepare() {
	r.once.Do(func() {
		r.checking, r.open, r.lacking = make(chan struct{}, 1), make(chan struct{}), make(chan struct{}, 1)
	})
}

// Run looks again and again while something required is missing, also when the
// gate is open already: a repair must count without a restart. While everything
// is there it sleeps until a check finds out otherwise. It returns nil when ctx
// ends.
func (r *Readiness) Run(ctx context.Context) error {
	r.prepare()
	if r.Report().CheckedAt.IsZero() {
		_, _ = r.look(ctx, nil)
	}
	for {
		if r.Report().Ready {
			select {
			case <-r.lacking:
			case <-ctx.Done():
				return nil
			}
			continue
		}
		if err := sleep(ctx, positiveOr(r.Every, defaultReadinessEvery)); err != nil {
			return nil
		}
		_, _ = r.Recheck(ctx, "")
	}
}

// Recheck looks at the part with this ID and at everything that was missing. It
// does not run the programs again that were fine.
func (r *Readiness) Recheck(ctx context.Context, id string) (ReadinessReport, error) {
	r.prepare()
	known := make(map[string]ReadinessItem)
	for _, item := range r.Report().Items {
		if item.OK && item.ID != id {
			known[item.ID] = item
		}
	}
	return r.look(ctx, known)
}

// Refresh looks at every part now. Callers that arrive while another check runs
// share its answer.
func (r *Readiness) Refresh(ctx context.Context) (ReadinessReport, error) {
	r.prepare()
	return r.look(ctx, nil)
}

func (r *Readiness) look(ctx context.Context, known map[string]ReadinessItem) (ReadinessReport, error) {
	asked := r.Report().CheckedAt
	select {
	case r.checking <- struct{}{}:
	case <-ctx.Done():
		return ReadinessReport{}, ctx.Err()
	}
	defer func() { <-r.checking }()
	if last := r.Report(); known == nil && last.CheckedAt.After(asked) && r.now().Sub(last.CheckedAt) < time.Second {
		return last, nil // somebody else just looked while this caller waited
	}
	items := r.Check(ctx, known)
	if err := ctx.Err(); err != nil {
		return ReadinessReport{}, err // the programs were stopped, which says nothing
	}
	return r.store(items), nil
}

func (r *Readiness) store(items []ReadinessItem) ReadinessReport {
	report := ReadinessReport{CheckedAt: r.now(), Items: items}
	report.Ready = len(report.Missing()) == 0
	r.mu.Lock()
	changed := !sameItems(r.report.Items, items)
	r.report = report
	if report.Ready && !r.opened {
		r.opened, changed = true, true
		close(r.open)
	}
	r.mu.Unlock()
	if !report.Ready {
		select {
		case r.lacking <- struct{}{}:
		default:
		}
	}
	if changed && r.OnChange != nil {
		r.OnChange(report)
	}
	return report
}

// Release opens the gate although parts may be missing. It is for a server whose
// interface cannot start, so that nobody could complete the setup there.
func (r *Readiness) Release() {
	r.prepare()
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.opened {
		r.opened = true
		close(r.open)
	}
}

// Report returns the latest answer.
func (r *Readiness) Report() ReadinessReport {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.report
}

// Open reports whether the workers may run.
func (r *Readiness) Open() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.opened
}

// WaitReady returns nil when the workers may run, or the error of ctx.
func (r *Readiness) WaitReady(ctx context.Context) error {
	r.prepare()
	select {
	case <-r.open:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// CanLookUp reports whether links can be looked up: that needs yt-dlp only.
// Before the first look the answer is yes; the lookup itself finds out.
func (r *Readiness) CanLookUp() bool {
	report := r.Report()
	return report.CheckedAt.IsZero() || report.Item(PartYtDlp).OK
}

func (r *Readiness) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

// sameItems does not compare the details: the free space changes all the time.
func sameItems(a, b []ReadinessItem) bool {
	return slices.EqualFunc(a, b, func(x, y ReadinessItem) bool {
		return x.ID == y.ID && x.OK == y.OK && x.Required == y.Required
	})
}
