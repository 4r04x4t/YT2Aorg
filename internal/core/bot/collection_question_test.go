package bot

import (
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Whoever is asked for a collection and sends a new link instead must not be stuck with
// the question.
func TestALinkEndsTheQuestionForACollection(t *testing.T) {
	t.Parallel()
	bot, client, _ := telegramBotWithLimits(t, previewResolver(), nil)
	send(t, bot, 1, videoURL)
	tap(t, bot, lastSent(t, client), "collection:")
	wantText(t, lastSent(t, client).message.Text, "Send the identifier of a collection")

	send(t, bot, 1, "my collection")
	wantText(t, lastSent(t, client).message.Text, "not the name of a collection", "or a new link", "test_collection")

	send(t, bot, 1, video2URL)
	wantText(t, lastSent(t, client).message.Text, "Archive preview", "Collection: preservation")
	send(t, bot, 1, "other_collection")
	rejectText(t, lastSent(t, client).message.Text, "Collection: other_collection")
}

// The address of a collection is as good as its name.
func TestTheAddressOfACollectionIsAnAnswer(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"my_coll": "my_coll", "https://archive.org/details/my_coll": "my_coll", " https://archive.org/details/my_coll/?tab=about ": "my_coll",
		"my coll": "", "https://archive.org/details/": "", videoURL: "",
	} {
		if got := collectionOf(text); got != want {
			t.Errorf("%q is %q, want %q", text, got, want)
		}
	}
}

func TestCancelledRecordingSaysWhatIsLeft(t *testing.T) {
	t.Parallel()
	bot, _, _ := newTestBot(t)
	job := domain.Job{ID: "j", URL: videoURL, Kind: domain.JobLive, State: domain.JobCancelled, Identifier: "youtube-x"}
	wantText(t, bot.formatTelegramJob("en", 1, job), "stays public", "until you retry the job", "goes on without being recorded")
	wantText(t, bot.completionText("en", job), "stays public")
	job.Kind = domain.JobVideo
	rejectText(t, bot.formatTelegramJob("en", 1, job)+bot.completionText("en", job), "recording")
}
