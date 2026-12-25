package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	maxRunningShown = 20
	maxRecentShown  = 5
	// countPage is how many jobs that need attention are counted for a user.
	countPage = 100
)

// States of the queue.
const (
	ServerRunning = "running"
	// ServerPaused means that the setup is not complete.
	ServerPaused = "paused"
	// ServerHeld means that the queue waits for a repair, see ServerState.Hold.
	ServerHeld = "held"
)

// Severities of a notice.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
	SeverityInfo    = "info"
)

// Codes of a notice, in the order of their urgency.
const (
	NoticeSetup = "setup"
	// NoticePart means that the queue runs although something it needs is
	// missing now.
	NoticePart = "part_missing"
	// NoticeSite means that a site asked for a bot check and is left alone.
	NoticeSite    = "site_paused"
	NoticeCapFull = "cap_full"
	NoticeDisk    = "disk_low"
	NoticeCapNear = "cap_near"
	NoticeBlocked = "blocked"
	// NoticeWaiting counts the jobs that wait for one reason and go on by themselves.
	NoticeWaiting = "waiting"
	// NoticeLogin counts the jobs that start by themselves as soon as a login is added.
	NoticeLogin = "needs_session"
	NoticeDeno  = "deno"
	// NoticeUploadsHeld means that nothing is sent to archive.org until the owner decides
	// about a refused upload. NoticeHoldLow and NoticeHoldFull tell that the room for what
	// is recorded meanwhile runs out or is used up.
	NoticeUploadsHeld = UploadsHeldKind
	NoticeHoldLow     = "hold_room_low"
	NoticeHoldFull    = "hold_room_full"
)

// Notice is something that needs attention.
type Notice struct {
	Code, Severity string
	// Count is the number of jobs for NoticeBlocked, NoticeLogin and NoticeWaiting,
	// else 0.
	Count int
	// Reasons are the problem keys of the jobs of NoticeBlocked, the most frequent
	// first, and the one of NoticeWaiting.
	Reasons []string
	// Name is the job or item that holds the queue for ArchiveSpamKind.
	Name string
	// Bytes is the free space for NoticeDisk, Until the next period for the two
	// notices about the data cap, when NoticeSite ends, or when the first job of
	// NoticeWaiting runs.
	Bytes int64
	Until time.Time
	// Site is the host for NoticeSite.
	Site string
	// Uploads is the hold for the three notices about it.
	Uploads UploadHoldState
}

// WorkerState counts the workers of one kind.
type WorkerState struct{ Busy, Total int }

// ServerState is what everybody may know about the server.
type ServerState struct {
	Version   string
	StartedAt time.Time
	Time      time.Time
	// Ready reports that the setup was completed.
	Ready bool
	// LookUp reports that links can be looked up now.
	LookUp bool
	Queue  string
	// Hold is UploadsHeldKind, ProblemArchiveKeys, ProblemCookiesFile, ProblemDiskFull,
	// routeDownKind or ArchiveSpamKind while the queue is held. Streams are recorded all the same.
	Hold     string
	Telegram bool
	Video    WorkerState
	Live     WorkerState

	// left counts the jobs that a dead run left behind, see JobDesk.shown.
	left int64
	// uploads is the hold of the uploads, and repair the problem of the server that
	// holds the videos as well, or "".
	uploads UploadHoldState
	repair  string
	// refused names the job or item that holds the queue for ArchiveSpamKind.
	refused string
}

// DiskState is the space of the work directory.
type DiskState struct{ Free, Reserve int64 }

// DataCapState is the transfer budget of the present period.
type DataCapState struct {
	Limit, Used int64
	Period      string
	ResetsAt    time.Time
}

// Overview is the first page of the web interface. Disk, DataCap and Stats are
// nil for a user, and when they are unknown or not configured.
type Overview struct {
	Server  ServerState
	Notices []Notice
	Disk    *DiskState
	DataCap *DataCapState
	Stats   *domain.JobStats
	Running []domain.Job
	Recent  []domain.Job
}

// ServerView describes the running server.
type ServerView struct {
	Version   string
	StartedAt time.Time
	Telegram  bool
	// VideoWorkers and LiveWorkers are the sizes of the two worker pools.
	VideoWorkers, LiveWorkers int
	Jobs                      *JobDesk
	Readiness                 *Readiness
	// Hold is nil when the queue is never on hold.
	Hold QueueHoldControl
	// Uploads describes a hold of the uploads; nil means that there is none.
	Uploads func(context.Context) (UploadHoldState, error)
	// Disk and DataCap return nil for unknown or not configured.
	Disk    func(context.Context) *DiskState
	DataCap func(context.Context) *DataCapState
	// Sites, when set, tells which sites are left alone after a bot check.
	Sites *SiteDesk
	Now   func() time.Time
}

// Server returns the state of the server.
func (v *ServerView) Server(ctx context.Context, actor Actor) (ServerState, error) {
	if err := actor.check(); err != nil {
		return ServerState{}, err
	}
	state := ServerState{
		Version: v.Version, StartedAt: v.StartedAt.UTC(), Time: v.now(), Telegram: v.Telegram,
		Ready: v.Readiness.Open(), LookUp: v.Readiness.CanLookUp(), Queue: ServerRunning,
		Video: WorkerState{Total: v.VideoWorkers}, Live: WorkerState{Total: v.LiveWorkers},
	}
	if v.Uploads != nil {
		uploads, err := v.Uploads(ctx)
		if err != nil {
			return ServerState{}, fmt.Errorf("look whether uploads are held: %w", err)
		}
		state.uploads = uploads
	}
	refused, err := SpamHoldOf(ctx, v.Jobs.Store)
	if err != nil {
		return ServerState{}, fmt.Errorf("look for a hold of the queue: %w", err)
	}
	state.repair = v.hold()
	switch {
	case !state.Ready:
		state.Queue = ServerPaused
	case !state.uploads.Open():
		state.Queue, state.Hold = ServerHeld, UploadsHeldKind
	case refused != "": // no other repair lets a job start
		state.Queue, state.Hold, state.refused = ServerHeld, ArchiveSpamKind, refused
	case state.repair != "":
		state.Queue, state.Hold = ServerHeld, state.repair
	}
	// The workers are busy with the jobs of everybody.
	active, _, err := v.Jobs.List(ctx, LocalAdmin(), JobQuery{States: ActiveStates(), Limit: countPage})
	if err != nil {
		return ServerState{}, fmt.Errorf("count busy workers: %w", err)
	}
	for _, job := range active {
		switch {
		case job.State == domain.JobQueued:
			state.left++
		case job.Kind == domain.JobLive && job.ErrorKind != UploadsHeldKind:
			state.Live.Busy++
		default:
			state.Video.Busy++
		}
	}
	return state, nil
}

// Overview returns what the actor may see of the server and the queue.
func (v *ServerView) Overview(ctx context.Context, actor Actor) (Overview, error) {
	server, err := v.Server(ctx, actor)
	if err != nil {
		return Overview{}, err
	}
	overview := Overview{Server: server}
	if overview.Running, err = v.Jobs.running(ctx, actor, maxRunningShown); err != nil {
		return Overview{}, fmt.Errorf("list running jobs: %w", err)
	}
	recent := JobQuery{States: []domain.JobState{domain.JobDone}, LastEnded: true, Limit: maxRecentShown}
	if overview.Recent, _, err = v.Jobs.List(ctx, actor, recent); err != nil {
		return Overview{}, fmt.Errorf("list finished jobs: %w", err)
	}
	if !actor.Admin() {
		overview.Notices, err = v.ownNotices(ctx, actor)
		return overview, err
	}
	stats, err := v.Jobs.Store.Stats(ctx)
	if err != nil {
		return Overview{}, fmt.Errorf("count jobs: %w", err)
	}
	overview.Stats = waitingAgain(stats, server.left)
	if v.Disk != nil {
		overview.Disk = v.Disk(ctx)
	}
	if v.DataCap != nil {
		overview.DataCap = v.DataCap(ctx)
	}
	overview.Notices, err = v.notices(ctx, overview)
	return overview, err
}

// ownNotices lists what a user has to know about the own jobs.
func (v *ServerView) ownNotices(ctx context.Context, actor Actor) ([]Notice, error) {
	links, err := v.Jobs.UnfinishedLinks(ctx, actor)
	if err != nil {
		return nil, fmt.Errorf("list unfinished jobs: %w", err)
	}
	var notices []Notice
	if v.Sites != nil {
		pauses, err := v.Sites.PausedFor(ctx, links)
		if err != nil {
			return nil, err
		}
		notices = siteNotices(notices, pauses)
	}
	for _, counted := range []struct {
		code   string
		states []domain.JobState
	}{{NoticeLogin, []domain.JobState{domain.JobNeedsSession}}, {NoticeBlocked, StoppedStates()}} {
		jobs, _, err := v.Jobs.List(ctx, actor, JobQuery{States: counted.states, Limit: countPage})
		if err != nil {
			return nil, fmt.Errorf("count stopped jobs: %w", err)
		}
		notices = countNotice(notices, counted.code, len(jobs))
	}
	return v.withReasons(ctx, notices, domain.JobFilter{UserID: actor.UserID()})
}

// withReasons names why the stopped jobs of filter stopped, and adds a notice for every
// reason for which others wait.
func (v *ServerView) withReasons(ctx context.Context, notices []Notice, filter domain.JobFilter) ([]Notice, error) {
	counter, ok := v.Jobs.Store.(ports.StopCounter)
	if !ok {
		return notices, nil
	}
	stops, err := counter.CountStops(ctx, filter)
	if err != nil {
		return nil, err
	}
	stopped := slices.IndexFunc(notices, func(notice Notice) bool { return notice.Code == NoticeBlocked })
	for _, stop := range stops {
		key := ProblemKey(stop.Kind)
		switch {
		case stop.State == domain.JobQueued:
			// A paused site and a problem of the server have notices of their own.
			if !pausesSite(stop.Kind) && !holdsQueue(stop.Kind) {
				notices = append(notices, Notice{
					Code: NoticeWaiting, Severity: SeverityInfo, Count: stop.Count, Reasons: []string{key}, Until: stop.NextAt,
				})
			}
		case stopped >= 0 && !slices.Contains(notices[stopped].Reasons, key):
			notices[stopped].Reasons = append(notices[stopped].Reasons, key)
		}
	}
	return notices, nil
}

func siteNotices(notices []Notice, pauses []domain.SitePause) []Notice {
	for _, pause := range pauses {
		notices = append(notices, Notice{Code: NoticeSite, Severity: SeverityWarning, Site: pause.Site, Until: pause.Until})
	}
	return notices
}

// waitingAgain counts the jobs that a dead run left behind as waiting.
func waitingAgain(stats domain.JobStats, left int64) *domain.JobStats {
	if left == 0 {
		return &stats
	}
	stats.ByState = maps.Clone(stats.ByState)
	for _, state := range ActiveStates() {
		moved := min(left, stats.ByState[state])
		stats.ByState[state] -= moved
		stats.ByState[domain.JobQueued] += moved
		left -= moved
	}
	return &stats
}

// notices lists what needs the administrator, the most urgent first.
func (v *ServerView) notices(ctx context.Context, overview Overview) ([]Notice, error) {
	var notices []Notice
	if overview.Server.Queue == ServerPaused {
		notices = append(notices, Notice{Code: NoticeSetup, Severity: SeverityError})
	}
	notices = append(notices, holdNotices(overview.Server.uploads)...)
	if overview.Server.Queue == ServerHeld {
		switch {
		case overview.Server.repair != "":
			notices = append(notices, Notice{Code: overview.Server.repair, Severity: SeverityError})
		case overview.Server.refused != "" && overview.Server.Hold == ArchiveSpamKind:
			notices = append(notices, Notice{Code: overview.Server.Hold, Severity: SeverityError, Name: overview.Server.refused})
		}
	}
	if overview.Server.Ready && v.lacksPart(overview.Disk) {
		notices = append(notices, Notice{Code: NoticePart, Severity: SeverityError})
	}
	disk := overview.Disk
	if overview.Server.repair == ProblemDiskFull || overview.Server.uploads.Low {
		disk = nil // the first notice says so already
	}
	notices = append(notices, roomNotices(overview.DataCap, disk)...)
	if v.Sites != nil {
		pauses, err := v.Sites.paused(ctx)
		if err != nil {
			return nil, err
		}
		notices = siteNotices(notices, pauses)
	}
	stopped := 0
	for _, state := range StoppedStates() {
		stopped += int(overview.Stats.ByState[state])
	}
	notices = countNotice(notices, NoticeLogin, int(overview.Stats.ByState[domain.JobNeedsSession]))
	notices = countNotice(notices, NoticeBlocked, stopped)
	for _, item := range v.Readiness.Report().Items {
		if item.ID == PartDeno && !item.OK && !item.Required {
			notices = append(notices, Notice{Code: NoticeDeno, Severity: SeverityInfo})
		}
	}
	return v.withReasons(ctx, notices, domain.JobFilter{})
}

// holdNotices tells about a hold of the uploads and the room that is left meanwhile.
func holdNotices(hold UploadHoldState) []Notice {
	if hold.Open() {
		return nil
	}
	notices := []Notice{{Code: NoticeUploadsHeld, Severity: SeverityError, Uploads: hold}}
	switch {
	case hold.Full:
		notices = append(notices, Notice{Code: NoticeHoldFull, Severity: SeverityError, Bytes: hold.Room, Uploads: hold})
	case hold.Low:
		notices = append(notices, Notice{Code: NoticeHoldLow, Severity: SeverityWarning, Bytes: hold.Room, Uploads: hold})
	}
	return notices
}

// roomNotices tells what is running out: the data cap or the disk.
func roomNotices(budget *DataCapState, disk *DiskState) []Notice {
	var notices []Notice
	if budget != nil && budget.Used >= budget.Limit {
		notices = append(notices, Notice{Code: NoticeCapFull, Severity: SeverityError, Until: budget.ResetsAt})
	}
	if disk != nil && disk.Free/2 < disk.Reserve {
		notices = append(notices, Notice{Code: NoticeDisk, Severity: SeverityWarning, Bytes: disk.Free})
	}
	if budget != nil && budget.Used < budget.Limit && budget.Used >= budget.Limit-budget.Limit/5 {
		notices = append(notices, Notice{Code: NoticeCapNear, Severity: SeverityWarning, Until: budget.ResetsAt})
	}
	return notices
}

// lacksPart reports that something required is missing. Too little space has a
// notice of its own as long as the space is known.
func (v *ServerView) lacksPart(disk *DiskState) bool {
	missing := v.Readiness.Report().Missing()
	return slices.ContainsFunc(missing, func(id string) bool { return id != PartWorkDir || disk == nil })
}

func countNotice(notices []Notice, code string, count int) []Notice {
	if count == 0 {
		return notices
	}
	return append(notices, Notice{Code: code, Severity: SeverityWarning, Count: count})
}

func (v *ServerView) hold() string {
	if v.Hold == nil {
		return ""
	}
	return v.Hold.State()
}

func (v *ServerView) now() time.Time {
	if v.Now != nil {
		return v.Now().UTC()
	}
	return time.Now().UTC()
}

// ActiveStates are the states of jobs that a worker has taken.
func ActiveStates() []domain.JobState {
	return []domain.JobState{domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying}
}

// StoppedStates are the states of jobs that wait for a decision of the user. A job
// that needs a login is not among them: it starts by itself when there is one.
func StoppedStates() []domain.JobState { return []domain.JobState{domain.JobBlocked, domain.JobFailed} }
