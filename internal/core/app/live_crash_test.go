package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// The server is killed after everything is archived and before the job store has
// the outcome. Whatever the site says then, the stream is not recorded again.
func TestFinishedRecordingIsNotRepeated(t *testing.T) {
	gap := answer("public", "was_live")
	gap.info.Duration = 2*testSegment.Seconds() + 120
	for name, then := range map[string]siteAnswer{
		"length unknown": answer("public", "was_live"),
		"video deleted":  refused(domain.ErrUnavailable),
		"gap":            gap,
	} {
		t.Run(name, func(t *testing.T) {
			b := newLiveBench(t)
			b.recorder.plays(segments("one", "two"))
			b.site.then(running(), running(), running(), answer("public", "was_live"))
			b.want(b.runWithoutOutcome(Options{Collection: "c"}), StatusDone, nil)
			b.site.then(then)
			b.want(b.run(Options{Collection: "c"}), StatusDone, nil)
			if n := len(b.recorder.requests); n != 1 {
				t.Errorf("recorded %d times", n)
			}
			b.wantArchived(map[string]string{segmentName(1): "one", segmentName(2): "two"})
			if !(&liveRun{dir: b.dir()}).cleaned() {
				t.Error("the work directory stays after the outcome is stored")
			}
		})
	}
}

// After a power failure the file of a segment can be gone while the ledger does not
// know yet that it was uploaded. The item tells.
func TestLedgerBehindTheDisk(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*contentArchive)
		want   Status
	}{
		"archived":        {func(*contentArchive) {}, StatusDone},
		"not in the item": {func(a *contentArchive) { delete(a.items[liveID], segmentName(1)) }, StatusFailed},
		"other size":      {func(a *contentArchive) { a.items[liveID][segmentName(1)] = "something else" }, StatusFailed},
	} {
		t.Run(name, func(t *testing.T) {
			b := newLiveBench(t)
			power := errors.New("power")
			b.recorder.plays(interrupted(power, "one"))
			b.want(b.run(Options{Collection: "c"}), StatusFailed, power)
			segments1, err := b.store.ListLiveSegments(t.Context(), b.job.ID)
			if err != nil || len(segments1) != 1 {
				t.Fatalf("ledger = %v, %v", segments1, err)
			}
			b.store = openDispatchStore(t, time.Now)
			segment := segments1[0]
			segment.UploadedAt = time.Time{}
			if _, err := b.store.Enqueue(t.Context(), b.job); err != nil {
				t.Fatal(err)
			}
			if err := b.store.SaveLiveSegment(t.Context(), segment); err != nil {
				t.Fatal(err)
			}
			tc.change(b.archive)
			b.tries = 1
			b.site.then(answer("public", "was_live"))
			b.recorder.plays(segments("two"))
			if result := b.run(Options{Collection: "c"}); result.Status != tc.want {
				t.Errorf("result = %s, %v; want %s", result.Status, result.Err, tc.want)
			}
		})
	}
}

// Another job for a stream of which archive.org holds only the first part must not
// call it archived.
func TestNewLiveJobForAPartlyArchivedStream(t *testing.T) {
	for name, tc := range map[string]struct {
		files  []string
		status Status
		want   error
	}{
		"first part": {[]string{segmentName(1)}, StatusBlocked, domain.ErrPartialItem},
		"everything": {[]string{segmentName(1), "live1.info.json"}, StatusSkipped, domain.ErrAlreadyArchived},
	} {
		t.Run(name, func(t *testing.T) {
			b := newLiveBench(t)
			item := domain.ExistingItem{Identifier: liveID, HasMedia: true}
			for _, file := range tc.files {
				item.Originals = append(item.Originals, domain.ArchivedFile{Name: file, Size: 1, MD5: "x"})
			}
			b.archive.foreign = &item
			b.want(b.run(Options{Collection: "c"}), tc.status, tc.want)
		})
	}
}

// keepingRunner is a runner that waits until its outcome is stored.
type keepingRunner struct {
	status Status
	stored func()
}

func (r keepingRunner) ArchiveMany(_ context.Context, urls []string, _ Options) (Report, error) {
	result := Result{URL: urls[0], Status: r.status}
	switch r.status {
	case StatusDone:
	case StatusSkipped:
		result.Err = domain.ErrKeptPrivate
	default:
		result.Err = errors.New("not yet")
	}
	return Report{Results: []Result{result}}, nil
}

func (r keepingRunner) OutcomeStored(context.Context) { r.stored() }

// brokenComplete is a job store that cannot finish a job.
type brokenComplete struct{ ports.JobStore }

func (brokenComplete) Complete(context.Context, domain.Job) error {
	return errors.New("disk I/O error")
}

// What the end of a job needs is given up only when nobody can ask for it again.
func TestRunnerLearnsThatItsOutcomeIsStored(t *testing.T) {
	for name, tc := range map[string]struct {
		status Status
		broken bool
		told   bool
	}{
		"done": {StatusDone, false, true}, "kept on the server": {StatusSkipped, false, true},
		"failed": {StatusFailed, false, false}, "not stored": {StatusDone, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			store := openDispatchStore(t, time.Now)
			job := mustDispatchEnqueue(t, store, domain.Job{URL: liveURL, Kind: domain.JobLive})
			told := false
			d := Dispatcher{Store: store, Owner: "worker", Wait: noWait, RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) {
				return keepingRunner{tc.status, func() {
					told = true
					if state := mustGetJob(t, store, job.ID).State; state != domain.JobDone && state != domain.JobSkipped {
						t.Errorf("told while the job is %s", state)
					}
				}}, nil
			}}
			if tc.broken {
				d.Store = brokenComplete{store}
			}
			if _, err := d.DispatchNext(t.Context()); (err != nil) != tc.broken {
				t.Fatal(err)
			}
			if told != tc.told {
				t.Errorf("told = %t", told)
			}
		})
	}
}
