package bot

import (
	"slices"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Many existing jobs need more than one message. The user must still read what
// happened to every other link of the list.
func TestLongArchiveReplyKeepsEveryLine(t *testing.T) {
	t.Parallel()

	const blocked, foreign, running, links = 20, 20, 21, 40
	for _, lang := range []string{"en", "hu"} {
		t.Run(lang, func(t *testing.T) {
			t.Parallel()
			stream := domain.Info{ID: "x", Extractor: "x", WebpageURL: watchURL(running), LiveStatus: "is_live"}
			bot, client, store := twoUserBot(t, func(options *Options) {
				options.Resolver = &listResolver{infos: map[string]domain.Info{watchURL(running): stream}}
				options.Users[1].Language = lang
				options.MaxQueuedJobs = blocked + 3 // the running job and two new ones
			})
			for i := range blocked {
				finishJob(t, store, domain.Job{URL: watchURL(i), UserID: 2, ChatID: 101}, domain.JobBlocked, "bot_check")
			}
			finishJob(t, store, domain.Job{URL: watchURL(foreign), UserID: 1, ChatID: 100}, domain.JobBlocked, "bot_check")
			finishJob(t, store, domain.Job{URL: watchURL(running), UserID: 2, ChatID: 101}, domain.JobDownloading, "")
			var file strings.Builder
			for i := range links {
				file.WriteString(watchURL(i) + "\n")
			}
			client.download = []byte(file.String())
			if err := bot.Handle(t.Context(), ports.TelegramUpdate{
				UserID: 2, ChatID: 101, Document: &ports.TelegramDocument{ID: "doc", Name: "links.txt"},
			}); err != nil {
				t.Fatal(err)
			}
			before, _, _ := client.snapshot()
			tap(t, bot, lastEdit(t, client), "archive:")
			sent, _, _ := client.snapshot()
			messages := append([]telegramOutgoing{lastEdit(t, client)}, sent[len(before):]...)

			wantText(t, messages[0].message.Text,
				bot.t(lang, "bot.queued", map[string]string{"count": "2"}),
				bot.bundle.N(lang, "bot.queue_partial", links-blocked-4, map[string]string{"limit": "23"}),
				bot.bundle.N(lang, "bot.existing_other", 1, nil),
				bot.t(lang, "bot.existing_not_live"))
			all := strings.Join(messageTexts(messages), "\n\n")
			for i := range blocked {
				wantText(t, all, "URL: "+watchURL(i)+"\n")
			}
			wantText(t, all, bot.moreText(lang, 1))
			if got := strings.Count(all, bot.t(lang, "bot.step_bot_check", map[string]string{"site": "youtube.com"})); got != blocked {
				t.Errorf("%d of %d blocked jobs name the whole next step", got, blocked)
			}
			if jobs := storedJobs(t, store); len(jobs) != blocked+4 {
				t.Errorf("stored %d jobs, want %d", len(jobs), blocked+4)
			}
		})
	}
}

func TestPagesEndBetweenParagraphs(t *testing.T) {
	t.Parallel()

	block := func(letter string, units int) string { return strings.Repeat(letter, units) }
	for _, test := range []struct {
		name  string
		text  string
		pages []string
	}{
		{"empty", "", []string{""}},
		{"one page", "a\n\nb", []string{"a\n\nb"}},
		{"exactly full", block("a", 4096), []string{block("a", 4096)}},
		{"paragraphs", block("a", 3000) + "\n\n" + block("b", 1000) + "\nc\n\n" + block("d", 200),
			[]string{block("a", 3000) + "\n\n" + block("b", 1000) + "\nc", block("d", 200)}},
		{"lines", block("a", 3000) + "\n" + block("b", 3000), []string{block("a", 3000), block("b", 3000)}},
		{"separator at the end of the page", block("a", 4096) + "\n\n" + "b", []string{block("a", 4096), "b"}},
		{"nothing after the page", block("a", 4096) + "\n\n", []string{block("a", 4096)}},
		{"no break", block("\U0001F600", 2049), []string{block("\U0001F600", 2048), "\U0001F600"}},
	} {
		if got := telegramTextPages(test.text); !slices.Equal(got, test.pages) {
			t.Errorf("%s: %d pages, want %d", test.name, len(got), len(test.pages))
		}
	}
}
