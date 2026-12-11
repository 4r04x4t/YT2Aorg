package bot

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestNeedsSessionAppearsInQueueAndCountsTowardLimit(t *testing.T) {
	bot, client, store := newTestBot(t)
	job := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, UserID: 1, ChatID: 100})
	leased, ok, err := store.Lease(t.Context(), "worker", time.Minute)
	if err != nil || !ok {
		t.Fatalf("lease: ok=%v err=%v", ok, err)
	}
	leased.State = domain.JobNeedsSession
	if err := store.Complete(t.Context(), leased); err != nil {
		t.Fatal(err)
	}
	bot.maxQueued = 1
	preview := &telegramPreview{Entries: []ports.Entry{{URL: video2URL}}}
	if _, err := bot.enqueuePreview(t.Context(), 1, 100, preview); !errors.Is(err, errTelegramQueueLimit) {
		t.Fatalf("enqueue with parked job: %v", err)
	}
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: 1, ChatID: 100, Text: "/queue"}); err != nil {
		t.Fatal(err)
	}
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: 1, ChatID: 100, Text: "/stats"}); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	if len(sent) != 2 || !strings.Contains(sent[0].message.Text, job.ID) ||
		!strings.Contains(sent[0].message.Text, "needs_session") ||
		!strings.Contains(sent[1].message.Text, "Blocked: 1") {
		t.Fatalf("queue and stats messages = %+v", sent)
	}
}
