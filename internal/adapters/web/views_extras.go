package web

import (
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// commentLimitsView is the most comments per video for each choice.
type commentLimitsView struct {
	Top int `json:"top"`
	All int `json:"all"`
}

func newCommentLimits(options domain.CommentOptions) commentLimitsView {
	limit := func(mode domain.CommentMode) int {
		options.Mode = mode
		return options.WithDefaults().Limit
	}
	return commentLimitsView{Top: limit(domain.CommentsTop), All: limit(domain.CommentsAll)}
}

// defaultExtrasView is what the settings of the server archive next to a video.
type defaultExtrasView struct {
	Comments      string            `json:"comments"`
	CommentLimits commentLimitsView `json:"comment_limits"`
	Chat          string            `json:"chat"`
}

func newDefaultExtras(defaults domain.JobOptions) defaultExtrasView {
	return defaultExtrasView{
		Comments: commentMode(defaults.Comments), CommentLimits: newCommentLimits(defaults.Comments), Chat: chatMode(defaults.Chat),
	}
}

func commentMode(options domain.CommentOptions) string {
	if options.Enabled() {
		return string(options.Mode)
	}
	return string(domain.CommentsOff)
}

func chatMode(mode domain.ChatMode) string {
	if mode.Enabled() {
		return string(mode)
	}
	return string(domain.ChatOff)
}

// Why something that was wanted is not there: the site has it for no video, or this
// video has none.
const (
	noneOnSite  = "site"
	noneOfVideo = "video"
)

// extrasView is what will be archived next to the videos.
type extrasView struct {
	defaultExtrasView
	CommentCount *int64 `json:"comment_count"`
	// Recording means that the chat is saved live, Emotes that its pictures are emotes.
	Recording bool `json:"recording"`
	Emotes    bool `json:"emotes"`
	// NoComments and NoChat say why something that is wanted is not there; they are
	// null when it is, or when nobody wants it.
	NoComments *string `json:"no_comments"`
	NoChat     *string `json:"no_chat"`
}

func newExtrasView(plan app.ExtrasPlan, limits commentLimitsView) extrasView {
	view := extrasView{
		defaultExtrasView: defaultExtrasView{
			Comments: commentMode(plan.Comments), CommentLimits: limits, Chat: chatMode(plan.Chat),
		},
		Recording: plan.Recording, Emotes: plan.Twitch,
	}
	if plan.Comments.Enabled() {
		view.CommentCount = positive(plan.CommentCount)
	}
	if plan.NoComments {
		view.NoComments = optionalText(noneOnSite)
	}
	if plan.NoChat {
		view.NoChat = optionalText(noneOnSite)
	}
	return view
}

// previewExtras says what the settings of the server archive next to the videos of a
// preview. Of an only video it is known what its page lacks, once it was read.
func previewExtras(preview *app.Preview, defaults domain.JobOptions) extrasView {
	plan, limits := preview.Extras(), newCommentLimits(defaults.Comments)
	if len(preview.Entries) != 1 {
		return newExtrasView(plan, limits)
	}
	video, known := preview.Videos[preview.Entries[0].URL]
	if known && video.Title == "" && video.Kind != domain.JobLive { // it is only shown after a login
		return newExtrasView(app.ExtrasPlan{Comments: defaults.Comments, Chat: defaults.Chat}, limits)
	}
	view := newExtrasView(plan, limits)
	if !known {
		return view
	}
	if view.NoComments == nil && !plan.Recording && defaults.Comments.Enabled() && !plan.Comments.Enabled() {
		view.NoComments = optionalText(noneOfVideo)
	}
	switch {
	case view.NoChat != nil || plan.Chat.Enabled() || !defaults.Chat.Enabled():
	case video.JustEnded: // the chat follows with the finished video
		view.Chat = chatMode(defaults.Chat)
	default:
		view.NoChat = optionalText(noneOfVideo)
	}
	return view
}

// jobExtrasView tells what a job archives next to its video. Held is what the item of a
// finished job holds, and null when that is not known. Gaps are what it lacks.
type jobExtrasView struct {
	Plan extrasView      `json:"plan"`
	Held *heldExtrasView `json:"held"`
	Gaps []extraGapView  `json:"gaps"`
}

type heldExtrasView struct {
	Comments *heldCommentsView `json:"comments"`
	Chat     *heldChatView     `json:"chat"`
}

type heldCommentsView struct {
	Count int `json:"count"`
	// Total is how many the page announced.
	Total *int64  `json:"total"`
	Cut   *string `json:"cut"`
}

type heldChatView struct {
	Events int `json:"events"`
	// LastSeconds is the position of the last event, and LengthSeconds the length of
	// the video: a site can end a replay early without saying so.
	LastSeconds     *int64 `json:"last_seconds"`
	LengthSeconds   *int64 `json:"length_seconds"`
	Avatars         bool   `json:"avatars"`
	Emotes          bool   `json:"emotes"`
	MissingPictures int    `json:"missing_pictures"`
	Incomplete      bool   `json:"incomplete"`
}

// extraGapView is something that an item lacks although it was wanted.
type extraGapView struct {
	Extra    string `json:"extra"`
	Gap      string `json:"gap"`
	Reason   string `json:"reason"`
	Pictures *int64 `json:"pictures"`
}

func newJobExtrasView(job domain.Job) jobExtrasView {
	extras := app.ExtrasOf(job)
	view := jobExtrasView{
		Plan: newExtrasView(extras.Plan, newCommentLimits(job.Options.Comments)), Held: newHeldView(extras.Held),
		Gaps: make([]extraGapView, len(extras.Gaps)),
	}
	for at, gap := range extras.Gaps {
		view.Gaps[at] = extraGapView{
			Extra: string(gap.Extra), Gap: string(gap.Gap), Reason: gap.Reason(), Pictures: positive(gap.Pictures),
		}
	}
	return view
}

func newHeldView(held *domain.ExtrasReport) *heldExtrasView {
	if held == nil {
		return nil
	}
	view := &heldExtrasView{}
	if c := held.Comments; c != nil {
		view.Comments = &heldCommentsView{Count: c.Count, Total: positive(c.Total), Cut: optionalText(string(c.Cut))}
	}
	if c := held.Chat; c != nil {
		view.Chat = &heldChatView{
			Events: c.Lines, LastSeconds: positive(c.Last.Seconds()), LengthSeconds: positive(c.Length.Seconds()),
			Avatars: c.Avatars, Emotes: c.Emotes, MissingPictures: c.MissingPictures, Incomplete: c.Incomplete,
		}
	}
	return view
}
