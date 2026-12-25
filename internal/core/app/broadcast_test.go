package app

import (
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestNobodyKeeps(t *testing.T) {
	t.Parallel()

	for address, want := range map[string]bool{
		broadcastURL(1): true, watchedArchives: true, watchedTwitch: true, watchedTwitch + "/live": true,
		watchedTwitch + "/videos": true, directURL("316341660369"): true,
		watchedTwitch + "/videos?filter=highlights": false, watchedTwitch + "/clips": false,
		"https://clips.twitch.tv/InventedClip-1": false, videoURL: false, "https://www.twitch.tv/directory": false,
	} {
		if got := NobodyKeeps(TestCollection, videoURL, address); got != want {
			t.Errorf("NobodyKeeps(%s) = %t, want %t", address, got, want)
		}
		if NobodyKeeps("opensource_movies", address) {
			t.Errorf("a permanent collection does not keep %s", address)
		}
	}
}

func TestBroadcastStart(t *testing.T) {
	t.Parallel()

	started := time.Date(2026, time.December, 16, 18, 55, 20, 0, time.UTC)
	broadcast := pastBroadcast(1, "900001", started)
	other := broadcast
	other.Extractor = "youtube"
	for name, tt := range map[string]struct {
		info domain.Info
		want time.Time
	}{
		"past broadcast": {broadcast, started},
		"highlight":      {pastBroadcast(1, "", started), time.Time{}},
		"another site":   {other, time.Time{}},
	} {
		if got := BroadcastStart(tt.info); !got.Equal(tt.want) {
			t.Errorf("%s: %s, want %s", name, got, tt.want)
		}
	}
}
