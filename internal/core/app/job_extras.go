package app

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
)

// JobExtras says what a job archives next to its video.
type JobExtras struct {
	Plan ExtrasPlan
	// Held is what the item holds. It is nil until the job is done, and for a job
	// that an older version finished, which did not note it.
	Held *domain.ExtrasReport
	// Gaps are what the item lacks of what was wanted.
	Gaps []*ExtraWarning
}

// ExtrasOf returns what is known about the extras of a job.
func ExtrasOf(job domain.Job) JobExtras {
	extras := JobExtras{Plan: planOf(job)}
	if job.State != domain.JobDone {
		return extras
	}
	if job.ExtrasNoted {
		extras.Held = &job.Extras
	}
	if lacksSomething(job.ErrorKind) {
		extras.Gaps, _ = storedGaps(job.ErrorMessage)
	}
	return extras
}

// planOf returns the plan that the settings of a job lead to. The address tells more
// than the settings: Twitch has no comments, and the chat of a stream that it does not
// keep is gone with the stream.
func planOf(job domain.Job) ExtrasPlan {
	target, _ := links.Twitch(job.URL)
	chat, comments := job.Options.Chat, job.Options.Comments
	switch {
	case target.Kind == links.TwitchStream:
		return ExtrasPlan{Recording: true, NoChat: chat.Enabled(), NoComments: comments.Enabled()}
	case target.Kind == links.TwitchVideo:
		return ExtrasPlan{Chat: chat, Twitch: true, NoComments: comments.Enabled(), Recording: job.Kind == domain.JobLive}
	case job.Kind == domain.JobLive:
		return PlanRecording(chat)
	default:
		return ExtrasPlan{Comments: comments, Chat: chat}
	}
}

// storedGap matches the beginning of every text that ExtraWarning.Error returns.
var storedGap = regexp.MustCompile(`(comments|chat replay) (?:(not complete)|(without a readable page)|` +
	`without (\d+) profile pictures|with (\d+) emotes only as text|not archived): `)

// storedGaps reads back the gaps that noteExtras has stored with a finished job. all is
// false when the message says something else, too.
func storedGaps(message string) (gaps []*ExtraWarning, all bool) {
	starts := storedGap.FindAllStringSubmatchIndex(message, -1)
	for i, at := range starts {
		end := len(message)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		gap := &ExtraWarning{Extra: ExtraComments, Gap: GapAll, Err: storedError(strings.TrimSpace(message[at[1]:end]))}
		if message[at[2]:at[3]] != string(ExtraComments) {
			gap.Extra = ExtraChat
		}
		switch {
		case at[4] >= 0:
			gap.Gap = GapPart
		case at[6] >= 0:
			gap.Gap = GapPage
		case at[8] >= 0:
			gap.Gap = GapPictures
			gap.Pictures, _ = strconv.Atoi(message[at[8]:at[9]]) // digits only
		case at[10] >= 0:
			gap.Gap, gap.Emotes = GapPictures, true
			gap.Pictures, _ = strconv.Atoi(message[at[10]:at[11]])
		}
		gaps = append(gaps, gap)
	}
	return gaps, len(starts) > 0 && starts[0][0] == 0
}

// storedError is an error of which only the text is left.
type storedError string

func (e storedError) Error() string { return string(e) }

// Is recognises the known reasons by their text.
func (e storedError) Is(target error) bool {
	return target != nil && target.Error() != "" && strings.Contains(string(e), target.Error())
}
