package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

func extrasText(t *testing.T, lang string) ExtrasText {
	t.Helper()
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	return ExtrasText{Bundle: bundle, Lang: lang}
}

// eachLanguage calls test with the texts of every language. check fails for a
// text that is missing, which would show its key, or not distinct.
func eachLanguage(t *testing.T, test func(text ExtrasText, check func(string))) {
	t.Helper()
	for _, lang := range i18n.Supported() {
		seen := map[string]bool{}
		test(extrasText(t, lang), func(got string) {
			t.Helper()
			if got == "" || strings.Contains(got, "extras.") || strings.ContainsAny(got, "{}") || seen[got] {
				t.Errorf("%s: %q", lang, got)
			}
			seen[got] = true
		})
	}
}

func TestExtrasWarningsHaveTexts(t *testing.T) {
	reasons := []error{domain.ErrBotCheck, context.DeadlineExceeded, domain.ErrNeedsSpace, domain.ErrDataCap, domain.ErrIncompleteDownload,
		errTooLarge, errNoneSent, errOtherVideo, errPicturesRefused, errPictureLimit, errors.New("odd reason")}
	eachLanguage(t, func(text ExtrasText, check func(string)) {
		for _, extra := range []Extra{ExtraComments, ExtraChat} {
			for _, gap := range []Gap{GapAll, GapPart, GapPage} {
				for _, reason := range reasons {
					check(text.Warning(&ExtraWarning{Extra: extra, Gap: gap, Err: fmt.Errorf("fetch: %w", reason)}))
				}
			}
		}
		for _, missing := range []int{1, 40} {
			check(text.Warning(&ExtraWarning{Extra: ExtraChat, Gap: GapPictures, Pictures: missing, Err: errPictureLimit}))
		}
	})
	if got := extrasText(t, "en").Warning(errors.New("plain")); got != "plain" {
		t.Errorf("another error = %q", got)
	}
}

func TestExtrasResultsHaveTexts(t *testing.T) {
	eachLanguage(t, func(text ExtrasText, check func(string)) {
		for _, chat := range []domain.ChatReport{{Lines: 1}, {Lines: 5}, {Lines: 1, Length: time.Hour}, {Lines: 5, Length: time.Hour}} {
			for _, avatars := range []bool{false, true} {
				for _, incomplete := range []bool{false, true} {
					chat.Avatars, chat.Incomplete = avatars, incomplete
					check(text.Archived(domain.ExtrasReport{Chat: &chat}))
				}
			}
		}
		check(text.Archived(domain.ExtrasReport{Comments: &domain.CommentsReport{Count: 1}}))
		check(text.Archived(domain.ExtrasReport{Comments: &domain.CommentsReport{Count: 3}}))
		check(text.Archived(domain.ExtrasReport{Comments: &domain.CommentsReport{Count: 3, Total: 9, Cut: domain.CutLimit}}))
		if got := text.Archived(domain.ExtrasReport{}); got != "" {
			t.Errorf("%s: nothing is described as %q", text.Lang, got)
		}
	})
	chat := domain.ChatReport{Lines: 340, Last: 12 * time.Second, Length: 3*time.Hour + 10*time.Minute}
	if got := extrasText(t, "en").Archived(domain.ExtrasReport{Chat: &chat}); got != "chat replay (340 events, the last one at 0:00:12 of 3:10:00)" {
		t.Errorf("chat = %q", got)
	}
	lost := domain.CommentsReport{Count: 3, Total: 4000, Cut: domain.CutFewer}
	if got := extrasText(t, "en").Archived(domain.ExtrasReport{Comments: &lost}); got != "3 of about 4000 comments" {
		t.Errorf("comments = %q", got)
	}
}

func TestExtrasPlansHaveTexts(t *testing.T) {
	eachLanguage(t, func(text ExtrasText, check func(string)) {
		for _, mode := range []domain.CommentMode{domain.CommentsTop, domain.CommentsAll} {
			check(text.Job(extrasJob(domain.JobVideo, domain.CommentOptions{Mode: mode, Limit: 4}, "")))
			check(text.Plan(ExtrasPlan{Comments: domain.CommentOptions{Mode: mode, Limit: 4}, CommentCount: 8, Chat: domain.ChatMessages}))
		}
		for _, kind := range []domain.JobKind{"", domain.JobLive} {
			check(text.Job(extrasJob(kind, domain.CommentOptions{}, domain.ChatMessages)))
			check(text.Job(extrasJob(kind, domain.CommentOptions{}, domain.ChatMessagesAndAvatars)))
		}
		nothing := text.Job(extrasJob(domain.JobVideo, domain.CommentOptions{Mode: domain.CommentsOff}, domain.ChatOff))
		// A recording gets no comments.
		nothing += text.Job(extrasJob(domain.JobLive, domain.CommentOptions{Mode: domain.CommentsAll}, domain.ChatOff))
		if nothing != "" {
			t.Errorf("%s: nothing is described as %q", text.Lang, nothing)
		}
	})
}
