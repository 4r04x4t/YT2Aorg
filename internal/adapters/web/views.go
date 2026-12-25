package web

import (
	"net/url"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// maxTextRunes bounds every text that comes from a video site.
	maxTextRunes = 300
	// maxVideosShown bounds the videos of one preview.
	maxVideosShown = 200
	archiveHost    = "https://archive.org/"
)

// clean makes text from a video site safe to show.
func clean(text string) string { return app.CleanText(text, maxTextRunes) }

type ownerView struct {
	ID    int64 `json:"id"`
	Local bool  `json:"local"`
}

func newOwnerView(id int64) ownerView { return ownerView{ID: id, Local: id == 0} }

type progressView struct {
	Step           string     `json:"step"`
	File           *string    `json:"file"`
	DoneBytes      int64      `json:"done_bytes"`
	TotalBytes     *int64     `json:"total_bytes"`
	TotalEstimated bool       `json:"total_estimated"`
	BytesPerSecond *int64     `json:"bytes_per_second"`
	SecondsLeft    *int64     `json:"seconds_left"`
	UpdatedAt      *time.Time `json:"updated_at"`
}

func newProgressView(progress *app.JobProgress) *progressView {
	if progress == nil {
		return nil
	}
	return &progressView{
		Step: progress.Step, File: optionalText(clean(progress.File)), DoneBytes: progress.Done,
		TotalBytes: positive(progress.Total), TotalEstimated: progress.Estimated,
		BytesPerSecond: positive(progress.BytesPerSecond), SecondsLeft: positive(progress.Left.Seconds()),
		UpdatedAt: optionalTime(progress.UpdatedAt),
	}
}

type problemView struct {
	Key       string  `json:"key"`
	OnHold    bool    `json:"on_hold"`
	Continues bool    `json:"continues"`
	Command   *string `json:"command"`
	Detail    *string `json:"detail"`
}

type jobView struct {
	ID          string        `json:"id"`
	URL         string        `json:"url"`
	Title       *string       `json:"title"`
	Site        string        `json:"site"`
	Kind        string        `json:"kind"`
	State       string        `json:"state"`
	Collection  *string       `json:"collection"`
	Streams     string        `json:"streams"`
	Identifier  *string       `json:"identifier"`
	ItemURL     *string       `json:"item_url"`
	Attempts    int           `json:"attempts"`
	MaxAttempts int           `json:"max_attempts"`
	NextRunAt   *time.Time    `json:"next_run_at"`
	Problem     *problemView  `json:"problem"`
	CanRetry    bool          `json:"can_retry"`
	CanCancel   bool          `json:"can_cancel"`
	Owner       ownerView     `json:"owner"`
	Progress    *progressView `json:"progress"`
	CreatedAt   *time.Time    `json:"created_at"`
	UpdatedAt   *time.Time    `json:"updated_at"`
	StartedAt   *time.Time    `json:"started_at"`
	FinishedAt  *time.Time    `json:"finished_at"`
}

// jobDetailView also tells what was recorded of a stream, and what is archived next to
// the video.
type jobDetailView struct {
	jobView
	Live   *liveView     `json:"live"`
	Extras jobExtrasView `json:"extras"`
}

type liveView struct {
	PartsUploaded   int        `json:"parts_uploaded"`
	FromStart       bool       `json:"from_start"`
	FirstCapturedAt *time.Time `json:"first_captured_at"`
}

func (s *Server) jobView(actor app.Actor, job domain.Job) jobView {
	problem := s.deps.Jobs.Problem(actor, job)
	view := jobView{
		ID: job.ID, URL: webLink(job.URL), Title: optionalText(clean(job.Options.Title)), Site: siteOf(job.URL),
		Kind: jobKind(job.Kind), State: string(job.State), Collection: optionalText(job.Options.Collection),
		Streams: string(job.Options.Fetch.Mode()), Identifier: optionalText(clean(job.Identifier)),
		ItemURL: itemLink(job, problem), Attempts: job.Attempts, MaxAttempts: s.deps.Limits.MaxAttempts,
		CanRetry: app.CanRetry(job), CanCancel: app.CanCancel(job.State), Owner: newOwnerView(job.UserID),
		CreatedAt: optionalTime(job.CreatedAt), UpdatedAt: optionalTime(job.UpdatedAt),
		StartedAt: optionalTime(job.StartedAt), FinishedAt: optionalTime(job.FinishedAt),
	}
	if job.State == domain.JobQueued && !app.OnHold(job) && job.NotBefore.After(s.deps.Now()) {
		view.NextRunAt = optionalTime(job.NotBefore)
	}
	if until, waits := app.ArchiveWait(job, s.deps.Now()); waits {
		view.NextRunAt = optionalTime(until)
	}
	if problem != nil {
		view.Problem = &problemView{
			Key: problem.Key, OnHold: problem.OnHold, Continues: problem.Continues,
			Command: optionalText(problem.Command), Detail: optionalText(clean(problem.Detail)),
		}
	}
	switch job.State {
	case domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying:
		view.Progress = newProgressView(s.deps.Hub.Progress(job.ID))
	}
	return view
}

func (s *Server) jobViews(actor app.Actor, jobs []domain.Job) []jobView {
	views := make([]jobView, len(jobs))
	for at, job := range jobs {
		views[at] = s.jobView(actor, job)
	}
	return views
}

// itemLink is the item of a job. For a problem whose next step is to look at an
// item it is the one in the way.
func itemLink(job domain.Job, problem *app.JobProblem) *string {
	link := job.ItemURL
	if job.State == domain.JobDone || problem != nil && app.ItemInTheWay(problem.Key) {
		link = app.ItemPage(job)
	}
	if !strings.HasPrefix(link, archiveHost) {
		return nil
	}
	return &link
}

// webLink passes on links that a browser can open; everything else becomes
// empty, so that no page ever offers a javascript: address.
func webLink(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
		return ""
	}
	return u.String()
}

func siteOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return clean(u.Hostname())
}

func jobKind(kind domain.JobKind) string {
	if kind == "" {
		kind = domain.JobVideo
	}
	return string(kind)
}

type noticeView struct {
	Code     string         `json:"code"`
	Severity string         `json:"severity"`
	Count    *int64         `json:"count"`
	Params   map[string]any `json:"params"`
}

type workerView struct {
	Busy  int `json:"busy"`
	Total int `json:"total"`
}

type workersView struct {
	Video workerView `json:"video"`
	Live  workerView `json:"live"`
}

type serverView struct {
	Version   string      `json:"version"`
	StartedAt *time.Time  `json:"started_at"`
	Time      *time.Time  `json:"time"`
	Ready     bool        `json:"ready"`
	LookUp    bool        `json:"look_up"`
	Queue     string      `json:"queue"`
	Hold      *string     `json:"hold"`
	Telegram  bool        `json:"telegram"`
	Workers   workersView `json:"workers"`
}

type diskView struct {
	FreeBytes    int64 `json:"free_bytes"`
	ReserveBytes int64 `json:"reserve_bytes"`
}

type dataCapView struct {
	LimitBytes int64      `json:"limit_bytes"`
	UsedBytes  int64      `json:"used_bytes"`
	Period     string     `json:"period"`
	ResetsAt   *time.Time `json:"resets_at"`
}

type countsView struct {
	Queued       int64 `json:"queued"`
	Active       int64 `json:"active"`
	Blocked      int64 `json:"blocked"`
	NeedsSession int64 `json:"needs_session"`
	Failed       int64 `json:"failed"`
	Done         int64 `json:"done"`
	Skipped      int64 `json:"skipped"`
	Cancelled    int64 `json:"cancelled"`
}

type overviewView struct {
	Server  serverView   `json:"server"`
	Notices []noticeView `json:"notices"`
	Disk    *diskView    `json:"disk"`
	DataCap *dataCapView `json:"data_cap"`
	Counts  *countsView  `json:"counts"`
	Running []jobView    `json:"running"`
	Recent  []jobView    `json:"recent"`
}

func newServerView(state app.ServerState) serverView {
	return serverView{
		Version: state.Version, StartedAt: optionalTime(state.StartedAt), Time: optionalTime(state.Time),
		Ready: state.Ready, LookUp: state.LookUp, Queue: state.Queue, Hold: optionalText(state.Hold), Telegram: state.Telegram,
		Workers: workersView{Video: workerView(state.Video), Live: workerView(state.Live)},
	}
}

func (s *Server) overviewView(actor app.Actor, overview app.Overview) overviewView {
	view := overviewView{
		Server: newServerView(overview.Server), Notices: make([]noticeView, len(overview.Notices)),
		Running: s.jobViews(actor, overview.Running), Recent: s.jobViews(actor, overview.Recent),
	}
	for at, notice := range overview.Notices {
		view.Notices[at] = newNoticeView(notice)
	}
	if disk := overview.Disk; disk != nil {
		view.Disk = &diskView{FreeBytes: disk.Free, ReserveBytes: disk.Reserve}
	}
	if budget := overview.DataCap; budget != nil {
		view.DataCap = &dataCapView{
			LimitBytes: budget.Limit, UsedBytes: budget.Used, Period: budget.Period, ResetsAt: optionalTime(budget.ResetsAt),
		}
	}
	if overview.Stats != nil {
		view.Counts = newCountsView(*overview.Stats)
	}
	return view
}

func newNoticeView(notice app.Notice) noticeView {
	view := noticeView{
		Code: notice.Code, Severity: notice.Severity, Count: positive(notice.Count), Params: map[string]any{},
	}
	switch notice.Code {
	case app.NoticeDisk:
		view.Params["bytes"] = notice.Bytes
	case app.NoticeCapFull, app.NoticeCapNear:
		view.Params["time"] = optionalTime(notice.Until)
	case app.NoticeUploadsHeld:
		view.Params["name"] = clean(notice.Uploads.Name())
		view.Params["files"], view.Params["waiting"] = notice.Uploads.Segments, notice.Uploads.Bytes
	case app.NoticeHoldLow, app.NoticeHoldFull:
		view.Params["bytes"] = notice.Bytes
	case app.NoticeBlocked:
		if len(notice.Reasons) > 0 {
			view.Params["reasons"] = notice.Reasons
		}
	case app.NoticeWaiting:
		view.Params["reasons"], view.Params["time"] = notice.Reasons, optionalTime(notice.Until)
	case app.ArchiveSpamKind:
		view.Params["name"] = clean(notice.Name)
	case app.NoticeSite:
		view.Params["site"], view.Params["time"] = clean(notice.Site), optionalTime(notice.Until)
	}
	return view
}

func newCountsView(stats domain.JobStats) *countsView {
	view := &countsView{
		Queued: stats.ByState[domain.JobQueued], Blocked: stats.ByState[domain.JobBlocked],
		NeedsSession: stats.ByState[domain.JobNeedsSession],
		Failed:       stats.ByState[domain.JobFailed], Done: stats.ByState[domain.JobDone],
		Skipped: stats.ByState[domain.JobSkipped], Cancelled: stats.ByState[domain.JobCancelled],
	}
	for _, state := range app.ActiveStates() {
		view.Active += stats.ByState[state]
	}
	return view
}
