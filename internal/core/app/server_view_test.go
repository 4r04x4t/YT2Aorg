package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func noticeCodes(overview Overview) string {
	var codes []string
	for _, notice := range overview.Notices {
		codes = append(codes, notice.Code)
	}
	return strings.Join(codes, " ")
}

func overviewOf(t *testing.T, view *ServerView, actor Actor) Overview {
	t.Helper()
	overview, err := view.Overview(t.Context(), actor)
	wantErr(t, "overview", err, nil)
	return overview
}

// A queue that runs without yt-dlp must not look healthy.
func TestLostPartIsANotice(t *testing.T) {
	t.Parallel()

	view, _, _, disk := serverView(t)
	parts := &partChecker{missing: map[string]bool{}, looks: map[string]int{}}
	view.Readiness = &Readiness{Check: parts.check}
	look := func() Overview {
		t.Helper()
		wantErr(t, "check", second(view.Readiness.Refresh(t.Context())), nil)
		return overviewOf(t, view, LocalAdmin())
	}
	overview := look()
	wantEqual(t, "complete server", noticeCodes(overview), "")
	wantEqual(t, "lookups of a complete server", overview.Server.LookUp, true)
	parts.set(PartYtDlp, true)
	overview = look()
	wantEqual(t, "without yt-dlp", noticeCodes(overview), NoticePart)
	wantEqual(t, "queue without yt-dlp", overview.Server.Queue, ServerRunning)
	wantEqual(t, "lookups without yt-dlp", overview.Server.LookUp, false)
	parts.set(PartYtDlp, false)
	wantEqual(t, "after the repair", noticeCodes(look()), "")

	view.Readiness = &Readiness{}
	view.Readiness.Release()
	view.Readiness.report = ReadinessReport{Items: []ReadinessItem{{ID: PartWorkDir, Required: true}}}
	disk.Free = 5
	wantEqual(t, "too little space has its own notice", noticeCodes(overviewOf(t, view, LocalAdmin())), NoticeDisk)
	view.Disk = nil
	wantEqual(t, "a folder that cannot be used", noticeCodes(overviewOf(t, view, LocalAdmin())), NoticePart)
}

func TestPausedSiteIsANotice(t *testing.T) {
	t.Parallel()

	view, _, _, _ := serverView(t)
	desk, store, clock := siteDesk(t)
	view.Sites = desk
	view.Readiness.Release()
	wantEqual(t, "no pause", noticeCodes(overviewOf(t, view, LocalAdmin())), "")
	until := clock.now().Add(time.Hour).UTC()
	(&Dispatcher{Store: store, Now: clock.now}).pauseSite(t.Context(), link(1), until)
	overview := overviewOf(t, view, LocalAdmin())
	wantEqual(t, "pause", noticeCodes(overview), NoticeSite)
	wantEqual(t, "site", overview.Notices[0].Site, "youtube.com")
	wantEqual(t, "until", overview.Notices[0].Until, until)
	clock.advance(time.Hour)
	wantEqual(t, "after the pause", noticeCodes(overviewOf(t, view, LocalAdmin())), "")
}

// After a power failure the store still says "downloading".
func TestJobOfADeadRunWaits(t *testing.T) {
	t.Parallel()

	intake, _, clock := testIntake(t)
	idle := false
	desk := &JobDesk{Store: intake.Store, Intake: intake, Idle: func() bool { return idle }}
	view := &ServerView{Jobs: desk, Readiness: &Readiness{}, VideoWorkers: 1, Now: clock.now}
	view.Readiness.Release()
	id := mustDispatchEnqueue(t, intake.Store, domain.Job{URL: link(1), UserID: 1}).ID
	job, _, err := intake.Store.Lease(t.Context(), "w", time.Minute)
	wantErr(t, "lease", err, nil)
	job.State = domain.JobDownloading
	wantErr(t, "download", intake.Store.Update(t.Context(), job), nil)

	check := func(what string, state domain.JobState, busy int) {
		t.Helper()
		overview := overviewOf(t, view, LocalAdmin())
		wantEqual(t, what+": busy workers", overview.Server.Video.Busy, busy)
		wantEqual(t, what+": running jobs", len(overview.Running), busy)
		wantEqual(t, what+": waiting jobs", overview.Stats.ByState[domain.JobQueued], int64(1-busy))
		wantEqual(t, what+": active jobs", overview.Stats.ByState[domain.JobDownloading], int64(busy))
		got, err := desk.Get(t.Context(), testUser(t, 1, false), id)
		wantErr(t, "get", err, nil)
		wantEqual(t, what+": state", got.State, state)
	}
	check("a worker has it", domain.JobDownloading, 1)
	idle = true
	check("no worker runs", domain.JobQueued, 0)
	idle = false
	clock.advance(time.Minute)
	check("the lease ran out", domain.JobQueued, 0)
	stored, err := intake.Store.Get(t.Context(), id)
	wantErr(t, "stored job", err, nil)
	wantEqual(t, "the store is unchanged", stored.State, domain.JobDownloading)
	cancelled, err := desk.Cancel(t.Context(), LocalAdmin(), id)
	wantErr(t, "cancel", err, nil)
	wantEqual(t, "cancelled", cancelled.State, domain.JobCancelled)
}

// A job that was added long ago but is archived now belongs to the newest ones.
func TestRecentlyArchivedCountsFromTheEnd(t *testing.T) {
	t.Parallel()

	intake, _, clock := testIntake(t)
	desk := &JobDesk{Store: intake.Store, Intake: intake}
	view := &ServerView{Jobs: desk, Readiness: &Readiness{}, Now: clock.now}
	archive := func() {
		t.Helper()
		clock.advance(time.Minute)
		job, ok, err := intake.Store.Lease(t.Context(), "w", time.Hour)
		if err != nil || !ok {
			t.Fatalf("lease: %v %v", ok, err)
		}
		job.State = domain.JobDone
		wantErr(t, "complete", intake.Store.Complete(t.Context(), job), nil)
	}
	old := mustDispatchEnqueue(t, intake.Store, domain.Job{URL: link(99)})
	wantErr(t, "cancel", intake.Store.Cancel(t.Context(), old.ID), nil)
	for n := range 7 {
		clock.advance(time.Minute)
		mustDispatchEnqueue(t, intake.Store, domain.Job{URL: link(n)})
		archive()
	}
	wantErr(t, "retry", second(desk.Retry(t.Context(), LocalAdmin(), old.ID)), nil)
	archive()
	recent := overviewOf(t, view, LocalAdmin()).Recent
	wantEqual(t, "shown jobs", len(recent), maxRecentShown)
	wantEqual(t, "the last archived job", recent[0].URL, link(99))
	wantEqual(t, "the one before", recent[1].URL, link(6))
	added, _, err := desk.List(t.Context(), LocalAdmin(), JobQuery{States: []domain.JobState{domain.JobDone}, Limit: 20})
	wantErr(t, "list", err, nil)
	wantEqual(t, "the last added job", added[0].URL, link(6))
}

// A hold of the uploads comes first, with the room that is left for recordings. A problem of
// the server that also holds the videos is still shown.
func TestAHoldOfTheUploadsIsANotice(t *testing.T) {
	t.Parallel()

	view, held, _, disk := serverView(t)
	view.Readiness.Release()
	state := UploadHoldState{UploadHold: domain.UploadHold{Item: otherItem}, Segments: 3, Bytes: 5}
	var err error
	view.Uploads = func(context.Context) (UploadHoldState, error) { return state, err }
	overview := overviewOf(t, view, LocalAdmin())
	wantEqual(t, "held", noticeCodes(overview), NoticeUploadsHeld)
	wantEqual(t, "queue", overview.Server.Queue+" "+overview.Server.Hold, ServerHeld+" "+UploadsHeldKind)
	wantEqual(t, "what waits", overview.Notices[0].Uploads, state)

	state.Low, state.Room, disk.Free = true, 7, 1
	wantEqual(t, "little room", noticeCodes(overviewOf(t, view, LocalAdmin())), NoticeUploadsHeld+" "+NoticeHoldLow)
	state.Full, held.state = true, ProblemDiskFull
	wantEqual(t, "no room", noticeCodes(overviewOf(t, view, LocalAdmin())), NoticeUploadsHeld+" "+NoticeHoldFull+" "+ProblemDiskFull)

	err = errors.New("locked")
	if _, got := view.Server(t.Context(), LocalAdmin()); !errors.Is(got, err) {
		t.Errorf("err = %v", got)
	}
}
