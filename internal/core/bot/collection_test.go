package bot

import (
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Everybody who is asked for a collection is told which ones there are.
// archive.org creates an own one only for users with at least 50 items.
func TestCollectionQuestionsNameWhatToSend(t *testing.T) {
	t.Parallel()

	const list = "https://www.youtube.com/playlist?list=PLaaaaaaaaaaaaaaaa"
	for lang, own := range map[string]string{"en": "at least 50 items", "hu": "legalább 50 eleme"} {
		resolver := previewResolver()
		resolver.entries[list] = []ports.Entry{{ID: "a", URL: videoURL}, {ID: "b", URL: video2URL}}
		bot, client, store := telegramBotWithLimits(t, resolver, func(options *Options) {
			options.DefaultOptions.Collection = ""
			options.Users[0].Language = lang
		})
		send(t, bot, 1, list)
		preview := lastSent(t, client)
		for _, button := range []string{"archive:", "collection:"} {
			tap(t, bot, preview, button)
			text := lastSent(t, client).message.Text
			wantText(t, text, "opensource_movies", "test_collection", "30 ", own)
			checkRendered(t, text)
		}
		if jobs := storedJobs(t, store); len(jobs) != 0 {
			t.Errorf("%d jobs without a collection", len(jobs))
		}
		send(t, bot, 1, "test_collection")
		tap(t, bot, preview, "archive:")
		if jobs := storedJobs(t, store); len(jobs) != 2 || jobs[0].Options.Collection != "test_collection" {
			t.Errorf("jobs = %+v", jobs)
		}
	}
}
