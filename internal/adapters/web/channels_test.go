package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// request follows the addition of a channel until it ended.
func (b *browser) addition(form body) channelRequestView {
	b.f.t.Helper()
	var request channelRequestView
	b.call("POST", "/api/v1/channel-requests", form, http.StatusAccepted, &request)
	eventually(b.f.t, "the channel request ends", func() bool {
		state, err := b.f.deps.ChannelRequests.Get(b.f.actor(b.owner()), request.ID)
		return err == nil && state.State != app.RequestChecking
	})
	b.get("/api/v1/channel-requests/"+request.ID, &request)
	return request
}

func TestAddChannel(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	b := f.login(userID)
	form := body{
		"url": "https://www.youtube.com/channel/" + exampleChannel, "collection": "test_collection", "auto": true,
		"sections": []string{"videos"}, "interval_seconds": 900, "cron": nil, "quiet_from": "23:00", "quiet_to": "06:00",
		"delay_seconds": 60, "daily_videos": 20, "daily_bytes": 0, "backfill": true, "chat": "messages",
	}
	added := b.addition(form)
	path := "/api/v1/channel-requests/" + added.ID
	shows(t, "added", b.get(path, nil), body{
		"state": "done", "created": true, "error": nil, "channel.id": exampleChannel, "channel.delay_seconds": 60,
		"channel.quiet_from": "23:00", "channel.backfill": true, "channel.chat": "messages", "channel.interval_seconds": 900,
		"channel.cron": nil, "channel.owner.id": userID,
	})
	again := b.addition(form)
	wantEqual(t, "own channel was created again", again.Created, false)
	wantEqual(t, "own channel is hidden", again.Channel == nil, false)
	foreign := f.login(otherID).addition(form)
	wantEqual(t, "state of a foreign channel", foreign.State, "done")
	wantEqual(t, "foreign channel was created again", foreign.Created, false)
	wantEqual(t, "foreign channel is hidden", foreign.Channel == nil, true)
	f.login(otherID).refused("GET", path, nil, http.StatusNotFound, "not_found")
}

// TestAddTwitchChannel is about the sections, which Twitch names in its own way.
func TestAddTwitchChannel(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	b := f.login(userID)
	form := func(section string) body {
		return body{
			"url": "https://www.twitch.tv/ExampleStreamer", "collection": "opensource_movies", "auto": true,
			"sections": []string{section}, "interval_seconds": 900, "cron": nil, "quiet_from": nil, "quiet_to": nil,
			"delay_seconds": 0, "daily_videos": 0, "daily_bytes": 0, "backfill": false,
		}
	}
	added := b.addition(form("broadcasts"))
	shows(t, "added", b.get("/api/v1/channel-requests/"+added.ID, nil), body{
		"state": "done", "created": true, "error": nil, "channel.id": "twitch-examplestreamer", "channel.name": "examplestreamer",
	})
	const path = "/api/v1/channels/twitch-examplestreamer"
	b.call("PATCH", path, body{"sections": []string{"broadcasts", "clips"}}, http.StatusOK, nil)
	b.refused("PATCH", path, body{"sections": []string{"videos"}}, 422, "channel_sections")
	b.refused("POST", "/api/v1/channel-requests", form("videos"), 422, "channel_sections")
}

func TestChannelSettingsAreChecked(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.addChannel(userID)
	b := f.login(userID)
	path := "/api/v1/channels/" + exampleChannel
	for name, test := range map[string]struct {
		change      body
		code, field string
		status      int
	}{
		"no collection":       {body{"collection": ""}, "collection_required", "collection", 422},
		"null collection":     {body{"collection": nil}, "collection_required", "collection", 422},
		"bad collection":      {body{"collection": "two words"}, "collection_invalid", "collection", 422},
		"no section":          {body{"sections": []string{}}, "channel_sections", "sections", 422},
		"unknown section":     {body{"sections": []string{"news"}}, "channel_sections", "sections", 422},
		"cron":                {body{"cron": "every day"}, "channel_cron", "cron", 422},
		"cron and interval":   {body{"cron": "0 * * * *", "interval_seconds": 900}, "channel_cron", "cron", 422},
		"half quiet hours":    {body{"quiet_from": "22:00"}, "channel_quiet", "quiet_from", 422},
		"equal quiet hours":   {body{"quiet_from": "22:00", "quiet_to": "22:00"}, "channel_quiet", "quiet_from", 422},
		"negative interval":   {body{"interval_seconds": -1}, "channel_number", "interval_seconds", 422},
		"huge interval":       {body{"interval_seconds": 1 << 40}, "channel_number", "interval_seconds", 422},
		"negative delay":      {body{"delay_seconds": -1}, "channel_number", "delay_seconds", 422},
		"negative videos":     {body{"daily_videos": -1}, "channel_number", "daily_videos", 422},
		"negative bytes":      {body{"daily_bytes": -1}, "channel_number", "daily_bytes", 422},
		"too often":           {body{"interval_seconds": 60}, "channel_interval", "interval_seconds", 422},
		"too often with cron": {body{"cron": "* * * * *"}, "channel_interval", "interval_seconds", 422},
		"chat":                {body{"chat": "everything"}, "bad_request", "chat", 400},
		"wrong type":          {body{"daily_videos": "many"}, "bad_request", "", 400},
		"the address":         {body{"url": "https://www.youtube.com/@other"}, "bad_request", "", 400},
	} {
		failure := b.refused("PATCH", path, test.change, test.status, test.code)
		if test.field != "" && (failure.Field == nil || *failure.Field != test.field) {
			t.Errorf("%s: field = %v, want %s", name, failure.Field, test.field)
		}
	}
	b = f.login(userID)
	form := func(change body) body {
		form := body{"url": "https://www.youtube.com/@example", "collection": "mine"}
		for key, value := range change {
			form[key] = value
		}
		return form
	}
	b.refused("POST", "/api/v1/channel-requests", form(body{"url": ""}), 422, "channel_link")
	b.refused("POST", "/api/v1/channel-requests", form(body{"url": watch("a")}), 422, "channel_link")
	b.refused("POST", "/api/v1/channel-requests", body{"url": "https://www.youtube.com/@example"}, 422, "collection_required")
	b.refused("POST", "/api/v1/channel-requests", form(body{"cron": "x"}), 422, "channel_cron")
	b.refused("POST", "/api/v1/channel-requests", form(body{"interval_seconds": 60}), 422, "channel_interval")
	if len(f.resolver.urls) != 0 {
		t.Errorf("wrong settings caused lookups: %v", f.resolver.urls)
	}
}

func TestPatchChangesOnlyWhatItNames(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.addChannel(userID)
	b, path := f.login(userID), "/api/v1/channels/"+exampleChannel
	patch := func(change body) channelView {
		t.Helper()
		var channel channelView
		b.call("PATCH", path, change, http.StatusOK, &channel)
		return channel
	}
	if channel := patch(body{"daily_videos": 5, "delay_seconds": 21600, "interval_seconds": nil, "cron": nil}); channel.DailyVideos != 5 ||
		channel.DelaySeconds != 21600 || *channel.IntervalSeconds != 900 || channel.Collection != "test_collection" || !channel.Auto {
		t.Errorf("channel = %+v", channel)
	}
	if channel := patch(body{"cron": "0 3 * * *"}); channel.IntervalSeconds != nil || *channel.Cron != "0 3 * * *" {
		t.Errorf("cron = %+v", channel)
	}
	if channel := patch(body{"interval_seconds": 3600}); channel.Cron != nil || *channel.IntervalSeconds != 3600 {
		t.Errorf("interval = %+v", channel)
	}
	patch(body{"quiet_from": "22:00", "quiet_to": "06:00"})
	if channel := patch(body{"quiet_from": nil, "quiet_to": nil, "auto": false}); channel.QuietFrom != nil || channel.State != "manual" {
		t.Errorf("quiet hours = %+v", channel)
	}
}

func TestChannelErrorsAreExplained(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	for err, code := range map[error]string{
		domain.ErrBotCheck: "channel_bot_check", context.DeadlineExceeded: "channel_timeout",
		domain.ErrInvalidInfo: "channel_unknown", domain.ErrUnavailable: "channel_unknown",
		domain.ErrLinkNotAllowed: "channel_not_allowed", domain.ErrUnsafeLink: "channel_unsafe",
		domain.ErrUnsupportedURL: "channel_link", errMarker: "internal", app.ErrNotReady: "not_ready",
	} {
		if got := f.server.requestFailure(err); got.Code != code {
			t.Errorf("%v = %q, want %q", err, got.Code, code)
		}
	}
	f.resolver.info = func(string) (domain.Info, error) { return domain.Info{}, domain.ErrBotCheck }
	failed := f.login(userID).addition(body{"url": "https://www.youtube.com/@example", "collection": "mine"})
	if failed.State != "failed" || failed.Error == nil || failed.Error.Code != "channel_bot_check" || failed.Channel != nil {
		t.Errorf("failed = %+v", failed)
	}
}

func TestChannelVideos(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.addChannel(userID)
	for id, state := range map[string]string{"a": "pending", "b": "premium_only", "c": "needs_auth", "d": "new\x00state"} {
		if _, err := f.store.UpsertObservation(t.Context(), domain.ChannelObservation{
			ChannelID: exampleChannel, VideoID: id, URL: watch(id), Title: "Video " + id, Availability: state, PublishedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	var videos videosView
	f.login(userID).get("/api/v1/channels/"+exampleChannel+"/videos", &videos)
	states := map[string]string{}
	for _, video := range videos.Videos {
		states[video.ID] = video.State
	}
	if states["a"] != "pending" || states["b"] != "members_only" || states["c"] != "private" || states["d"] != "new state" {
		t.Errorf("states = %v", states)
	}
	f.login(userID).refused("GET", "/api/v1/channels/"+exampleChannel+"/videos?limit=500", nil, 400, "bad_request")
	var channel channelView
	f.login(userID).get("/api/v1/channels/"+exampleChannel, &channel)
	if channel.Videos.Waiting != 1 || channel.Videos.Members != 1 || channel.Videos.Unavailable != 1 {
		t.Errorf("videos = %+v", channel.Videos)
	}
}

func TestTooManyChannelRequests(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.resolver.wait = make(chan struct{})
	b := f.login(userID)
	form := body{"url": "https://www.youtube.com/@example", "collection": "mine"}
	for range 5 {
		b.call("POST", "/api/v1/channel-requests", form, http.StatusAccepted, nil)
	}
	b.refused("POST", "/api/v1/channel-requests", form, http.StatusConflict, "channel_requests")
	if !strings.Contains(f.logs.String(), "POST /api/v1/channel-requests") {
		t.Error("the log does not name the route")
	}
}

// TestEveryVideoStateHasAText covers the states that the observer records: its own ones
// and the words of yt-dlp for a video that it has dealt with.
func TestEveryVideoStateHasAText(t *testing.T) {
	t.Parallel()

	bundle, err := i18n.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{
		ports.ObservationPending, ports.ObservationUpcoming, ports.ObservationLive, ports.ObservationPostLive,
		ports.ObservationUnavailable, ports.ObservationUnselected, ports.ObservationOlder, ports.ObservationOverLimit,
		"public", "unlisted", "login", "private", "needs_auth", "premium_only", "subscriber_only",
	} {
		key := "web.video." + videoStateName(state)
		for _, lang := range i18n.Supported() {
			if bundle.T(lang, key, nil) == key {
				t.Errorf("%s: the state %q has no text", lang, state)
			}
		}
	}
}
