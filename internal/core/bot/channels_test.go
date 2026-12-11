package bot

import (
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestChannelDuplicateAndChangedMessages(t *testing.T) {
	bot, client, _ := newTestBot(t)
	store := openDispatchStore(t, time.Now)
	bot.channels = &app.ChannelManager{Channels: store}
	parts := []string{"/channels", "add", "https://www.youtube.com/channel/UC0000000000000000000001", "preservation"}
	for range 2 {
		if err := bot.channelAdd(t.Context(), User{ID: 1}, 100, "en", parts); err != nil {
			t.Fatal(err)
		}
	}
	if err := bot.channelAccessError(t.Context(), 100, "en", domain.ErrChannelChanged); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	if len(sent) != 3 || !strings.Contains(sent[1].message.Text, "already watched") ||
		!strings.Contains(sent[2].message.Text, "changed") {
		t.Fatalf("channel responses = %+v", sent)
	}
}
