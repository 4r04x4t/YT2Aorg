package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/comments"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// ExtrasIncompleteKind is the ErrorKind of a finished job whose video is
// archived, but not everything that was wanted next to it.
const ExtrasIncompleteKind = "extras_incomplete"

// Extra is something archived next to a video.
type Extra string

// The extras.
const (
	ExtraComments Extra = "comments"
	ExtraChat     Extra = "chat"
)

// Gap says how much of an extra an item lacks.
type Gap string

// The gaps.
const (
	// GapAll means that the item holds nothing of the extra, GapPart that it holds
	// a part.
	GapAll  Gap = "missing"
	GapPart Gap = "part"
	// GapPage and GapPictures mean that only the readable page or some profile
	// pictures are missing.
	GapPage     Gap = "page"
	GapPictures Gap = "pictures"
)

// Reasons that only extras have.
var (
	errNoneSent   = errors.New("the page announces comments, but the site sent none")
	errOtherVideo = errors.New("the link leads to another video by now")
)

// ExtraWarning says what an item lacks although its video is archived.
type ExtraWarning struct {
	Extra Extra
	Gap   Gap
	// Pictures is how many pictures are missing with GapPictures.
	Pictures int
	Err      error
}

// Error implements error.
func (w *ExtraWarning) Error() string {
	name := "comments"
	if w.Extra == ExtraChat {
		name = "chat replay"
	}
	switch w.Gap {
	case GapPart:
		name += " not complete: "
	case GapPage:
		name += " without a readable page: "
	case GapPictures:
		name += " without " + strconv.Itoa(w.Pictures) + " profile pictures: "
	default:
		name += " not archived: "
	}
	return name + w.Err.Error()
}

// Unwrap returns the reason.
func (w *ExtraWarning) Unwrap() error { return w.Err }

// Reason names the reason for the message catalog; "failed" has no text of its
// own and needs the error.
func (w *ExtraWarning) Reason() string {
	for _, reason := range []struct {
		err  error
		name string
	}{
		{domain.ErrBotCheck, "bot_check"},
		{context.DeadlineExceeded, "timeout"},
		{domain.ErrNeedsSpace, "space"},
		{domain.ErrDataCap, "data_cap"},
		{errTooLarge, "too_large"},
		{errNoneSent, "none_sent"},
		{errOtherVideo, "other_video"},
		{errPicturesRefused, "pictures_refused"},
		{errPictureLimit, "picture_limit"},
		{domain.ErrIncompleteDownload, "incomplete"},
	} {
		if errors.Is(w.Err, reason.err) {
			return reason.name
		}
	}
	return "failed"
}

// minor reports whether single profile pictures are all that is missing. People
// delete theirs, so that is no reason to look at a job.
func (w *ExtraWarning) minor() bool {
	return w.Gap == GapPictures && !errors.Is(w.Err, errPicturesRefused) && !errors.Is(w.Err, context.DeadlineExceeded)
}

// botChecked reports whether the site asked for a bot check, for the video or
// for one of its extras. Either way it wants to be left alone for a while.
func (r Result) botChecked() bool {
	return errors.Is(r.Err, domain.ErrBotCheck) || slices.ContainsFunc(r.Warnings, func(err error) bool {
		return errors.Is(err, domain.ErrBotCheck)
	})
}

// withNotes adds to an item's metadata what the item lacks, in the "notes" field
// that archive.org shows to readers. Items without a gap get no note.
func withNotes(metadata domain.Metadata, extras domain.ExtrasReport, mode domain.CommentMode) domain.Metadata {
	var notes []string
	if c := extras.Comments; c != nil && c.Cut != domain.CutNone {
		notes = append(notes, "Comments of the original page: "+comments.Sentence(*c, mode))
	}
	if c := extras.Chat; c != nil && c.Incomplete {
		notes = append(notes, "The chat replay is not complete: fetching it ended early.")
	}
	if len(notes) > 0 {
		metadata.Set("notes", append(slices.Clone(metadata["notes"]), notes...)...)
	}
	return metadata
}

// ExtrasText puts plans, results and warnings into words.
type ExtrasText struct {
	Bundle *i18n.Bundle
	Lang   string
}

func (t ExtrasText) say(key string, args map[string]string) string {
	return t.Bundle.T(t.Lang, "extras."+key, args)
}

// Plan lists what is going to be archived next to the video, or returns "".
func (t ExtrasText) Plan(plan ExtrasPlan) string {
	var parts []string
	if plan.Comments.Enabled() {
		parts = append(parts, t.say("plan_comments_"+string(plan.Comments.Mode),
			map[string]string{"limit": strconv.Itoa(plan.Comments.WithDefaults().Limit)}))
		if plan.CommentCount > 0 {
			parts[0] += " " + t.say("plan_count", map[string]string{"count": strconv.Itoa(plan.CommentCount)})
		}
	}
	return strings.Join(append(parts, t.chatPlan(plan)...), "; ")
}

// Settings lists what a job archives next to a video that has it, or returns "".
func (t ExtrasText) Settings(kind domain.JobKind, options domain.CommentOptions, chat domain.ChatMode) string {
	if kind == domain.JobLive {
		return t.Plan(PlanRecording(chat))
	}
	return t.Plan(ExtrasPlan{Comments: options, Chat: chat})
}

func (t ExtrasText) chatPlan(plan ExtrasPlan) []string {
	key := "plan_chat"
	if plan.Recording {
		key = "plan_live_chat"
	}
	switch plan.Chat {
	case domain.ChatMessages:
		return []string{t.say(key, nil)}
	case domain.ChatMessagesAndAvatars:
		return []string{t.say(key+"_avatars", nil)}
	}
	return nil
}

// Archived lists what was archived next to the video, or returns "".
func (t ExtrasText) Archived(extras domain.ExtrasReport) string {
	var parts []string
	if c := extras.Comments; c != nil {
		args := map[string]string{"total": strconv.Itoa(c.Total)}
		if c.Cut != domain.CutNone && c.Total > c.Count {
			parts = append(parts, t.Bundle.N(t.Lang, "extras.comments_of", c.Count, args))
		} else {
			parts = append(parts, t.Bundle.N(t.Lang, "extras.comments", c.Count, args))
		}
	}
	if c := extras.Chat; c != nil {
		key := "chat"
		if c.Avatars {
			key = "chat_avatars"
		}
		if c.Incomplete {
			key += "_part"
		}
		parts = append(parts, t.say(key, map[string]string{"events": t.events(*c)}))
	}
	return strings.Join(parts, "; ")
}

// events tells how many events a chat replay has and how far it reaches.
func (t ExtrasText) events(chat domain.ChatReport) string {
	if chat.Length <= 0 {
		return t.Bundle.N(t.Lang, "extras.events", chat.Lines, nil)
	}
	return t.Bundle.N(t.Lang, "extras.events_until", chat.Lines,
		map[string]string{"last": clock(chat.Last), "length": clock(chat.Length)})
}

// clock writes a position in a video as h:mm:ss.
func clock(at time.Duration) string {
	seconds := int64(at / time.Second)
	return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}

// Warning explains a warning in one sentence. Other errors keep their own text.
func (t ExtrasText) Warning(err error) string {
	var warning *ExtraWarning
	if !errors.As(err, &warning) {
		return err.Error()
	}
	args := map[string]string{
		"reason": t.say("reason_"+warning.Reason(), map[string]string{"error": warning.Err.Error()}),
	}
	if warning.Gap == GapPictures {
		return t.Bundle.N(t.Lang, "extras.pictures_chat", warning.Pictures, args)
	}
	return t.say(string(warning.Gap)+"_"+string(warning.Extra), args)
}
