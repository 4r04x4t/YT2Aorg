package bot

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

type replacingChannelStore struct {
	ports.ChannelStore
}

func (s replacingChannelStore) GetChannel(ctx context.Context, id string) (domain.Channel, error) {
	original, err := s.ChannelStore.GetChannel(ctx, id)
	if err != nil {
		return domain.Channel{}, err
	}
	if err := s.DeleteChannel(ctx, id); err != nil {
		return domain.Channel{}, err
	}
	replacement := original
	replacement.UserID = 8
	if err := s.CreateChannel(ctx, replacement); err != nil {
		return domain.Channel{}, err
	}
	return original, nil
}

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

func TestChannelActionsDoNotAffectReplacementOwner(t *testing.T) {
	for _, action := range []string{"pause", "resume", "remove"} {
		t.Run(action, func(t *testing.T) {
			bot, client, _ := newTestBot(t)
			store := openDispatchStore(t, time.Now)
			channel := domain.Channel{
				ID: "channel", URL: "https://example.test/channel", Collection: "preservation",
				UserID: 2, Paused: action == "resume",
			}
			if err := store.CreateChannel(t.Context(), channel); err != nil {
				t.Fatal(err)
			}
			bot.channels = &app.ChannelManager{Channels: replacingChannelStore{ChannelStore: store}}
			if err := bot.channelAction(t.Context(), User{ID: 2}, 100, "en", action,
				[]string{"/channels", action, channel.ID}); err != nil {
				t.Fatal(err)
			}
			replacement, err := store.GetChannel(t.Context(), channel.ID)
			if err != nil || replacement.UserID != 8 || replacement.Paused != channel.Paused {
				t.Fatalf("replacement changed: %+v, %v", replacement, err)
			}
			sent, _, _ := client.snapshot()
			if len(sent) != 1 || !strings.Contains(sent[0].message.Text, "changed") {
				t.Fatalf("stale action response = %+v", sent)
			}
		})
	}
}

func TestChannelActionsAcceptCurrentSnapshot(t *testing.T) {
	bot, _, _ := newTestBot(t)
	store := openDispatchStore(t, time.Now)
	channel := domain.Channel{
		ID: "channel", URL: "https://example.test/channel", Collection: "preservation", UserID: 2,
	}
	if err := store.CreateChannel(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	bot.channels = &app.ChannelManager{Channels: store}
	for _, action := range []string{"pause", "resume", "remove"} {
		if err := bot.channelAction(t.Context(), User{ID: 2}, 100, "en", action,
			[]string{"/channels", action, channel.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.GetChannel(t.Context(), channel.ID); err == nil {
		t.Fatal("remove did not delete the channel")
	}
}
