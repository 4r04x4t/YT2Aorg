package web

import (
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type sessionUserView struct {
	ID    int64  `json:"id"`
	Local bool   `json:"local"`
	Role  string `json:"role"`
}

type limitsView struct {
	Links                  int `json:"links"`
	ListBytes              int `json:"list_bytes"`
	EntriesPerLink         int `json:"entries_per_link"`
	QueuedJobs             int `json:"queued_jobs"`
	Previews               int `json:"previews"`
	ChannelIntervalSeconds int `json:"channel_interval_seconds"`
}

type sessionView struct {
	User              sessionUserView `json:"user"`
	CSRF              string          `json:"csrf"`
	Language          *string         `json:"language"`
	Languages         []string        `json:"languages"`
	ExpiresAt         *time.Time      `json:"expires_at"`
	Sessions          int             `json:"sessions"`
	Version           string          `json:"version"`
	Build             string          `json:"build"`
	TimeZone          string          `json:"time_zone"`
	DefaultCollection *string         `json:"default_collection"`
	// DefaultExtras is what the server archives next to a video when nobody chose.
	DefaultExtras defaultExtrasView `json:"default_extras"`
	RetentionDays *int64            `json:"retention_days"`
	Limits        limitsView        `json:"limits"`
}

type setupItemView struct {
	ID       string   `json:"id"`
	State    string   `json:"state"`
	Required bool     `json:"required"`
	Detail   *string  `json:"detail"`
	Free     *int64   `json:"free_bytes"`
	Commands []string `json:"commands"`
}

type setupView struct {
	Ready     bool            `json:"ready"`
	CheckedAt *time.Time      `json:"checked_at"`
	Items     []setupItemView `json:"items"`
}

func newSetupView(report app.SetupReport) setupView {
	view := setupView{
		Ready: report.Ready, CheckedAt: optionalTime(report.CheckedAt), Items: make([]setupItemView, len(report.Items)),
	}
	for at, item := range report.Items {
		view.Items[at] = setupItemView{
			ID: item.ID, State: item.State, Required: item.Required,
			Detail: optionalText(item.Detail), Free: positive(item.Free), Commands: append([]string{}, item.Commands...),
		}
	}
	return view
}

type keysView struct {
	State   string  `json:"state"`
	Source  *string `json:"source"`
	Path    *string `json:"path"`
	Command *string `json:"command"`
}

func newKeysView(state app.KeysState) keysView {
	source := "file"
	switch {
	case state.Environment:
		source = "environment"
	case state.State == app.KeysMissing:
		source = ""
	}
	return keysView{State: state.State, Source: optionalText(source), Path: optionalText(state.Path)}
}

type settingView struct {
	Key       string  `json:"key"`
	Value     *string `json:"value"`
	IsDefault bool    `json:"is_default"`
	Hidden    bool    `json:"hidden"`
}

type settingsGroupView struct {
	ID    string        `json:"id"`
	Items []settingView `json:"items"`
}

type settingsView struct {
	ConfigFile     string              `json:"config_file"`
	ConfigExists   bool                `json:"config_exists"`
	EditCommand    *string             `json:"edit_command"`
	RestartCommand *string             `json:"restart_command"`
	Groups         []settingsGroupView `json:"groups"`
}

func newSettingsView(settings app.Settings) settingsView {
	view := settingsView{
		ConfigFile: settings.File, ConfigExists: settings.Exists, EditCommand: optionalText(settings.Edit),
		RestartCommand: optionalText(settings.Restart), Groups: make([]settingsGroupView, len(settings.Groups)),
	}
	for at, group := range settings.Groups {
		items := make([]settingView, len(group.Items))
		for i, item := range group.Items {
			items[i] = settingView{Key: item.Key, Value: optionalText(item.Value), IsDefault: item.Default, Hidden: item.Hidden}
			if item.Hidden {
				items[i].Value = nil
			}
		}
		view.Groups[at] = settingsGroupView{ID: group.ID, Items: items}
	}
	return view
}

type noteView struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params"`
}

type previewVideoView struct {
	URL             string  `json:"url"`
	Title           *string `json:"title"`
	Site            string  `json:"site"`
	Kind            string  `json:"kind"`
	Checked         bool    `json:"checked"`
	DurationSeconds *int64  `json:"duration_seconds"`
	SizeBytes       *int64  `json:"size_bytes"`
	// ItemURL is the archive.org page of a video that is archived already, JobID the
	// job that archived only a part of it and can add the rest.
	ItemURL *string    `json:"item_url"`
	JobID   *string    `json:"job_id"`
	Notes   []noteView `json:"notes"`
}

// deletionView is when a site deletes the oldest of its videos by itself.
type deletionView struct {
	StartedAt *time.Time `json:"started_at"`
	Earliest  *time.Time `json:"earliest"`
	Latest    *time.Time `json:"latest"`
}

func newDeletionView(started, earliest, latest time.Time) *deletionView {
	if latest.IsZero() {
		return nil
	}
	return &deletionView{StartedAt: optionalTime(started), Earliest: optionalTime(earliest), Latest: optionalTime(latest)}
}

type refusedView struct {
	Link   string         `json:"link"`
	Code   string         `json:"code"`
	Params map[string]any `json:"params"`
	// Command does on the server what the page refuses; only for an administrator.
	Command *string `json:"command"`
}

type previewView struct {
	ID                 string             `json:"id"`
	State              string             `json:"state"`
	LinksTotal         int                `json:"links_total"`
	LinksChecked       int                `json:"links_checked"`
	LinksAccepted      int                `json:"links_accepted"`
	VideoCount         int                `json:"video_count"`
	OpenCount          int                `json:"open_count"`
	ArchivedCount      int                `json:"archived_count"`
	ArchivedUnsure     bool               `json:"archived_unsure"`
	SizeBytes          *int64             `json:"size_bytes"`
	DurationSeconds    *int64             `json:"duration_seconds"`
	Videos             []previewVideoView `json:"videos"`
	VideosMore         int                `json:"videos_more"`
	Refused            []refusedView      `json:"refused"`
	RefusedMore        int                `json:"refused_more"`
	Collection         *string            `json:"collection"`
	CollectionRequired bool               `json:"collection_required"`
	Streams            string             `json:"streams"`
	Extras             *extrasView        `json:"extras"`
	Deletion           *deletionView      `json:"deletion"`
	// SiteDeletes means that the site deletes these videos after a while, so that a
	// collection that is emptied, too, leaves nothing of them.
	SiteDeletes bool `json:"site_deletes"`
	// Pauses are the sites that the server leaves alone after a bot check.
	Pauses    []pauseView `json:"pauses"`
	ExpiresAt *time.Time  `json:"expires_at"`
}

func (s *Server) previewView(actor app.Actor, board app.BoardPreview) previewView {
	defaults := s.deps.Previews.Intake.Defaults
	view := previewView{
		ID: board.ID, State: board.State, LinksTotal: board.LinksTotal, LinksChecked: board.LinksChecked,
		LinksAccepted: board.LinksAccepted, Videos: []previewVideoView{}, Refused: make([]refusedView, len(board.Refused)),
		RefusedMore: board.RefusedCount - len(board.Refused), Streams: string(defaults.Fetch.Mode()),
		ExpiresAt: optionalTime(board.ExpiresAt), Pauses: []pauseView{},
	}
	for at, refused := range board.Refused {
		view.Refused[at] = s.refusedView(actor, refused)
	}
	preview := board.Preview
	if preview == nil {
		return view
	}
	view.Pauses = pauseViews(preview.Pauses)
	view.VideoCount, view.Collection = preview.VideoCount, optionalText(preview.Options.Collection)
	view.OpenCount, view.ArchivedCount = preview.Open(), len(preview.Archived.Pages)
	view.ArchivedUnsure = preview.Archived.Partly || preview.Archived.Stopped
	extras := previewExtras(preview, defaults)
	oldest, deletion := preview.Deletion(s.deps.Now())
	view.Extras, view.Deletion = &extras, newDeletionView(oldest, deletion.Earliest, deletion.Latest)
	view.SiteDeletes = preview.NobodyKeeps(app.TestCollection)
	view.CollectionRequired = len(preview.Entries) > 1 && preview.Options.Collection == ""
	view.SizeBytes, view.DurationSeconds = positive(preview.Size), positive(preview.Duration.Seconds())
	view.Streams = string(preview.Options.Fetch.Mode())
	shown := preview.Entries[:min(len(preview.Entries), maxVideosShown)]
	view.VideosMore = len(preview.Entries) - len(shown)
	for _, entry := range shown {
		view.Videos = append(view.Videos, newPreviewVideoView(actor, preview, entry))
	}
	return view
}

// refusedView explains a link that was not accepted. A channel that is too large for a
// preview gets the command that archives it all the same.
func (s *Server) refusedView(actor app.Actor, refused app.RefusedLink) refusedView {
	view := refusedView{Link: refused.Text, Code: string(refused.Code), Params: map[string]any{}}
	switch refused.Code {
	case app.RefusedLinksLimit:
		view.Params["links"] = app.MaxLinks
	case app.RefusedEntriesLimit:
		view.Params["videos"], view.Params["total"] = s.bounds().EntriesPerLink, refused.Total
		view.Params["archived"], view.Params["left"] = refused.Archived, refused.Total-refused.Archived
	case app.RefusedSitePaused:
		view.Params["site"], view.Params["until"] = clean(refused.Site), optionalTime(refused.Until)
	}
	switch refused.Code {
	case app.RefusedEntriesLimit, app.RefusedListingTimeout:
		if link := webLink(refused.Text); link != "" && actor.Admin() && s.deps.AddCommand != nil {
			view.Command = optionalText(s.deps.AddCommand(link))
		}
	}
	return view
}

func newPreviewVideoView(actor app.Actor, preview *app.Preview, entry ports.Entry) previewVideoView {
	video, checked := preview.Videos[entry.URL]
	kind := video.Kind
	if kind == "" {
		kind = entry.Kind
	}
	view := previewVideoView{
		URL: webLink(entry.URL), Title: optionalText(clean(preview.TitleOf(entry))), Site: siteOf(entry.URL),
		Kind: jobKind(kind), Checked: checked, DurationSeconds: positive(video.Duration.Seconds()),
		SizeBytes: positive(video.Size), Notes: []noteView{},
	}
	if page := preview.Archived.Pages[entry.URL]; strings.HasPrefix(page, archiveHost) {
		view.ItemURL = &page
		return view
	}
	if job, cut := preview.Archived.Parts[entry.URL]; cut && actor.MayManage(job.UserID) {
		view.JobID = &job.ID
	}
	view.Notes = videoNotes(video)
	return view
}

// videoNotes tell what to know about a video before archiving it.
func videoNotes(video app.VideoState) []noteView {
	notes := []noteView{}
	add := func(code string, params map[string]any) { notes = append(notes, noteView{Code: code, Params: params}) }
	since := map[string]any{}
	if !video.Began.IsZero() {
		since["time"] = optionalTime(video.Began)
	}
	if video.Access != "" {
		add("access_"+video.Access, map[string]any{})
	}
	switch {
	case video.JustEnded:
		add("just_ended", map[string]any{})
	case video.AwaitsEnd:
		add("kept_by_site", map[string]any{})
	case video.FromNow:
		add("from_now", since)
	case video.Kind != domain.JobLive:
	case !video.Upcoming:
		add("live_now", map[string]any{})
	case video.StartsAt.IsZero():
		add("upcoming_unknown", map[string]any{})
	default:
		add("upcoming", map[string]any{"time": optionalTime(video.StartsAt)})
	}
	return notes
}

type archiveView struct {
	Queued        []jobView `json:"queued"`
	Existing      []jobView `json:"existing"`
	ExistingOther int       `json:"existing_other"`
	NoRoom        int       `json:"no_room"`
	NotRecorded   int       `json:"not_recorded"`
	// Awaited jobs wait for the end of a running stream, Archived videos need no job.
	Awaited  int `json:"awaited"`
	Archived int `json:"archived"`
	// Pauses are the sites of the new jobs that are left alone after a bot check.
	Pauses []pauseView `json:"pauses"`
}

type pauseView struct {
	Site  string     `json:"site"`
	Until *time.Time `json:"until"`
}

type channelVideosView struct {
	Waiting     int `json:"waiting"`
	Streams     int `json:"streams"`
	Members     int `json:"members"`
	Unavailable int `json:"unavailable"`
	// OverLimit videos are never let through by the daily limit of the channel.
	OverLimit int `json:"over_limit"`
}

// troubleView is a channel whose checks fail again and again.
type troubleView struct {
	Code     string     `json:"code"`
	Failures int        `json:"failures"`
	Since    *time.Time `json:"since"`
}

type channelView struct {
	ID              string            `json:"id"`
	URL             string            `json:"url"`
	Name            *string           `json:"name"`
	Collection      string            `json:"collection"`
	State           string            `json:"state"`
	Auto            bool              `json:"auto"`
	Paused          bool              `json:"paused"`
	Sections        []string          `json:"sections"`
	IntervalSeconds *int64            `json:"interval_seconds"`
	Cron            *string           `json:"cron"`
	QuietFrom       *string           `json:"quiet_from"`
	QuietTo         *string           `json:"quiet_to"`
	DelaySeconds    int64             `json:"delay_seconds"`
	DailyVideos     int               `json:"daily_videos"`
	DailyBytes      int64             `json:"daily_bytes"`
	Backfill        bool              `json:"backfill"`
	Chat            string            `json:"chat"`
	Comments        string            `json:"comments"`
	Videos          channelVideosView `json:"videos"`
	// Deletion is when the site deletes the oldest video that the channel still shows.
	Deletion *deletionView `json:"deletion"`
	Trouble  *troubleView  `json:"trouble"`
	// SkipsStreams means that a daily limit keeps streams from being recorded, and
	// NobodyKeeps that both the site and the collection delete the videos.
	SkipsStreams  bool       `json:"skips_streams"`
	NobodyKeeps   bool       `json:"nobody_keeps"`
	Owner         ownerView  `json:"owner"`
	LastCheckedAt *time.Time `json:"last_checked_at"`
	NextCheckAt   *time.Time `json:"next_check_at"`
	CreatedAt     *time.Time `json:"created_at"`
}

func newChannelView(channel domain.Channel, videos app.ChannelVideoStates) channelView {
	options := channel.Options
	state := "manual"
	switch {
	case channel.Paused:
		state = "paused"
	case channel.Auto:
		state = "automatic"
	}
	view := channelView{
		ID: channel.ID, URL: webLink(channel.URL), Name: optionalText(clean(options.Name)),
		Collection: channel.Collection, State: state,
		Auto: channel.Auto, Paused: channel.Paused, Sections: append([]string{}, options.Sections...),
		IntervalSeconds: positive(options.Interval.Seconds()), Cron: optionalText(options.Cron),
		QuietFrom: optionalText(options.QuietStart), QuietTo: optionalText(options.QuietEnd),
		DelaySeconds: int64(options.Delay.Seconds()), DailyVideos: options.DailyVideos,
		DailyBytes: options.DailyBytes, Backfill: options.Backfill, Chat: string(options.Chat),
		Comments: string(options.Comments.Mode), Videos: channelVideosView{
			Waiting: videos.Waiting, Streams: videos.Streams, Members: videos.Members, Unavailable: videos.Unavailable,
			OverLimit: videos.OverLimit,
		},
		Deletion:     newDeletionView(time.Time{}, videos.NextDeletionFrom, videos.NextDeletion),
		SkipsStreams: app.SkipsStreams(channel), NobodyKeeps: app.ChannelVanishes(channel), Owner: newOwnerView(channel.UserID),
		LastCheckedAt: optionalTime(channel.LastChecked), NextCheckAt: optionalTime(channel.NextCheck),
		CreatedAt: optionalTime(channel.CreatedAt),
	}
	if health := videos.Health; health.Trouble != "" {
		view.Trouble = &troubleView{Code: string(health.Trouble), Failures: health.Failures, Since: optionalTime(health.Since)}
	}
	return view
}

type channelRequestView struct {
	ID      string       `json:"id"`
	State   string       `json:"state"`
	Channel *channelView `json:"channel"`
	Created bool         `json:"created"`
	Error   *errorView   `json:"error"`
}

type observedView struct {
	ID          string     `json:"id"`
	URL         string     `json:"url"`
	Title       *string    `json:"title"`
	State       string     `json:"state"`
	PublishedAt *time.Time `json:"published_at"`
	UpdatedAt   *time.Time `json:"updated_at"`
}

func newObservedView(video domain.ChannelObservation) observedView {
	return observedView{
		ID: clean(video.VideoID), URL: webLink(video.URL), Title: optionalText(clean(video.Title)),
		State: observedState(video), PublishedAt: optionalTime(video.PublishedAt),
		UpdatedAt: optionalTime(video.UpdatedAt),
	}
}

// observedState says what became of a video. That the server has dealt with it means only
// that it has a job, which may have stopped.
func observedState(video domain.ChannelObservation) string {
	state := videoStateName(video.Availability)
	if state != "public" {
		return state
	}
	switch video.Job {
	case domain.JobBlocked, domain.JobFailed, domain.JobNeedsSession:
		return "stopped"
	case domain.JobQueued, domain.JobLeased, domain.JobDownloading, domain.JobUploading, domain.JobVerifying:
		return "queued"
	case domain.JobDone:
		return "archived"
	}
	return state
}

// videoStateName joins the states that mean the same for the user.
func videoStateName(state string) string {
	switch state {
	case "subscriber_only", "premium_only":
		return "members_only"
	case "needs_auth":
		return "private"
	case "login", "unlisted": // archived, although not everybody finds the original
		return "public"
	default:
		return clean(state)
	}
}
