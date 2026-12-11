package sqlstore

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/secretbox"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestAccessAndChannelStoresReportClosedDatabaseErrors(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "closed.sqlite"), WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	channel := domain.Channel{ID: "channel", Generation: "generation", PolicyRevision: 1}
	proxy := domain.Proxy{ID: "proxy", Label: "proxy", URL: "http://example.test", UserID: 1}
	session := domain.CookieSession{
		ID: "session", Name: "session", Site: "youtube.com", UserID: 1, Cookies: []byte("cookies"),
	}
	item := ports.ChannelFeedItem{ID: "video", URL: "https://youtube.com/watch?v=abcdefghijk"}
	tests := []struct {
		name string
		run  func() error
	}{
		{name: "upsert proxy", run: func() error { return store.UpsertProxy(t.Context(), proxy) }},
		{name: "get proxy", run: func() error { _, err := store.GetProxy(t.Context(), proxy.ID); return err }},
		{name: "list proxies", run: func() error { _, err := store.ListProxies(t.Context(), domain.ProxyFilter{UserID: 1}); return err }},
		{name: "set proxy health", run: func() error { return store.SetProxyHealth(t.Context(), proxy.ID, 1, time.Now()) }},
		{name: "delete proxy", run: func() error { return store.DeleteProxy(t.Context(), proxy.ID, 1) }},
		{name: "upsert session", run: func() error { return store.UpsertSession(t.Context(), session) }},
		{name: "get session", run: func() error { _, err := store.GetSession(t.Context(), session.ID); return err }},
		{name: "list sessions", run: func() error { _, err := store.ListSessions(t.Context(), domain.SessionFilter{UserID: 1}); return err }},
		{name: "set session health", run: func() error { return store.SetSessionHealth(t.Context(), session.ID, 1, time.Now()) }},
		{name: "delete session", run: func() error { return store.DeleteSession(t.Context(), session.ID, 1) }},
		{name: "recover proxy owner", run: func() error { return store.RecoverLegacyAccess(t.Context(), "proxy", proxy.ID, 1) }},
		{name: "recover session owner", run: func() error { return store.RecoverLegacyAccess(t.Context(), "session", session.ID, 1) }},
		{name: "update channel policy", run: func() error { return store.UpdateChannelPolicy(t.Context(), channel) }},
		{name: "update channel scan", run: func() error { return store.UpdateChannelScan(t.Context(), channel) }},
		{name: "set channel pause", run: func() error { return store.SetChannelPaused(t.Context(), channel.ID, true) }},
		{name: "set channel pause if current", run: func() error { return store.SetChannelPausedIfCurrent(t.Context(), channel, true) }},
		{name: "delete channel if current", run: func() error { return store.DeleteChannelIfCurrent(t.Context(), channel) }},
		{name: "add pending item", run: func() error { return store.AddPendingChannelItems(t.Context(), channel, []ports.ChannelFeedItem{item}) }},
		{name: "list pending items", run: func() error { _, err := store.ListPendingChannelItems(t.Context(), channel.ID, 0); return err }},
		{name: "remove pending item", run: func() error { return store.RemovePendingChannelItem(t.Context(), channel, item) }},
		{name: "list backfill checks", run: func() error { _, err := store.ListChannelBackfillChecks(t.Context(), channel.ID); return err }},
		{name: "set backfill check", run: func() error { return store.SetChannelBackfillCheck(t.Context(), channel, "videos", time.Now()) }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := test.run(); err == nil {
				t.Fatal("operation succeeded with a closed database")
			}
		})
	}
}
