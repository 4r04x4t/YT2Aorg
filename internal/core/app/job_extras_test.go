package app

import (
	"errors"
	"reflect"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// extrasJob is a job with these settings for comments and chat.
func extrasJob(kind domain.JobKind, comments domain.CommentOptions, chat domain.ChatMode) domain.Job {
	return domain.Job{Kind: kind, Options: domain.JobOptions{Comments: comments, Chat: chat}}
}

func TestExtrasOfAJob(t *testing.T) {
	t.Parallel()

	comments := domain.CommentOptions{Mode: domain.CommentsTop}
	job := extrasJob(domain.JobVideo, comments, domain.ChatMessages)
	job.State = domain.JobQueued
	if got, want := ExtrasOf(job), (JobExtras{Plan: ExtrasPlan{Comments: comments, Chat: domain.ChatMessages}}); !reflect.DeepEqual(got, want) {
		t.Errorf("waiting job = %+v", got)
	}

	result := Result{
		Extras: domain.ExtrasReport{Comments: &domain.CommentsReport{Count: 12}},
		Warnings: []error{
			&ExtraWarning{Extra: ExtraComments, Gap: GapPage, Err: domain.ErrNeedsSpace},
			&ExtraWarning{Extra: ExtraChat, Gap: GapAll, Err: domain.ErrBotCheck},
			ErrLiveEndMissed,
		},
	}
	job.State = domain.JobDone
	(&Dispatcher{}).noteExtras(&job, result)
	extras := ExtrasOf(job)
	if extras.Held == nil || extras.Held.Comments.Count != 12 || extras.Held.Chat != nil {
		t.Errorf("held = %+v", extras.Held)
	}
	if len(extras.Gaps) != 2 || extras.Gaps[0].Extra != ExtraComments || extras.Gaps[0].Gap != GapPage ||
		extras.Gaps[0].Reason() != "space" || extras.Gaps[1].Extra != ExtraChat || extras.Gaps[1].Gap != GapAll ||
		extras.Gaps[1].Reason() != "bot_check" {
		t.Errorf("gaps of %q = %+v", job.ErrorMessage, extras.Gaps)
	}

	// An older version noted nothing, which does not mean that there is nothing.
	job.Extras, job.ExtrasNoted = domain.ExtrasReport{}, false
	if extras := ExtrasOf(job); extras.Held != nil || len(extras.Gaps) != 2 {
		t.Errorf("job of an older version = %+v", extras)
	}
	// Other problems tell nothing about the extras, whatever their text is.
	job.ErrorKind, job.ErrorMessage = "unknown", "comments not archived: "+errors.New("odd").Error()
	if extras := ExtrasOf(job); extras.Gaps != nil {
		t.Errorf("gaps of another problem = %+v", extras.Gaps)
	}
}
