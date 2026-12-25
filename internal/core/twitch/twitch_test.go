package twitch

import (
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	folder  = "402d8c972894f35bd268_example_streamer_318000000001_1797970151"
	picture = "https://static-cdn.jtvnw.net/cf_vods/d3stzm2eumvgb4/" + folder + "//thumb/thumb0-320x180.jpg"
	waiting = "https://vod-secure.twitch.tv/_404/404_processing_320x180.png"
)

func TestBroadcastOf(t *testing.T) {
	want := Broadcast{Login: "example_streamer", StreamID: "318000000001", StartedAt: time.Unix(1797970151, 0).UTC()}
	if got, ok := BroadcastOf(picture); !ok || got != want {
		t.Errorf("got %+v %v", got, ok)
	}
	for _, other := range []string{"", waiting, "https://clips-media-assets2.twitch.tv/abc-preview-480x272.jpg"} {
		if got, ok := BroadcastOf(other); ok {
			t.Errorf("%s: %+v", other, got)
		}
	}
	if !StillRunning(waiting) || StillRunning(picture) || StillRunning("") {
		t.Error("a running broadcast is not recognised by its picture")
	}
}

func TestBroadcastOfInfo(t *testing.T) {
	list := "https://d3stzm2eumvgb4.cloudfront.net/" + folder + "/chunked/"
	for name, test := range map[string]struct {
		extractor, raw, id string
		started            int64
	}{
		"finished": {ExtractorVideo, `{"uploader_id":"example_streamer","timestamp":1797970160,"thumbnail":"` + picture + `"}`, "318000000001", 1797970151},
		"running":  {ExtractorVideo, `{"uploader_id":"example_streamer","timestamp":1797970160,"formats":[{"url":"` + list + `index-dvr.m3u8"}]}`, "318000000001", 1797970151},
		"highlight": {ExtractorVideo, `{"uploader_id":"example_streamer","timestamp":1797979999,"formats":[{"url":"` + list +
			`highlight-29601.m3u8"}],"thumbnail":"` + picture + `"}`, "", 1797979999},
		// Twitch may name the file of a highlight in another way than expected.
		"highlight, unknown address": {ExtractorVideo, `{"uploader_id":"example_streamer","timestamp":1797979999,"thumbnail":"` + picture + `"}`, "", 1797979999},
		"direct":                     {ExtractorStream, `{"uploader_id":"example_streamer","timestamp":1798021352}`, "42", 1798021352},
		"nothing known":              {ExtractorVideo, `{"timestamp":null,"formats":"x"}`, "", 0},
	} {
		got := BroadcastOfInfo(domain.Info{ID: "42", Extractor: test.extractor, Raw: []byte(test.raw)})
		started := int64(0)
		if !got.StartedAt.IsZero() {
			started = got.StartedAt.Unix()
		}
		if got.StreamID != test.id || started != test.started {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestDeletionOf(t *testing.T) {
	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	ago := func(days float64) time.Time { return now.Add(-time.Duration(days * float64(day))) }
	for name, test := range map[string]struct {
		started, oldest  time.Time
		earliest, latest time.Duration // after the start
	}{
		"new, nothing known":       {ago(1), time.Time{}, 7 * day, 60 * day},
		"channel shows ten days":   {ago(1), ago(10), 14 * day, 60 * day},
		"channel shows fifty days": {ago(1), ago(50), 60 * day, 60 * day},
		"a little late":            {ago(7.5), time.Time{}, 7 * day, 60 * day},
		"old itself":               {ago(53), time.Time{}, 60 * day, 60 * day},
	} {
		got := DeletionOf(test.started, test.oldest, now)
		if !got.Earliest.Equal(test.started.Add(test.earliest)) || !got.Latest.Equal(test.started.Add(test.latest)) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := DeletionOf(ago(100), time.Time{}, now); got != (Deletion{}) {
		t.Errorf("a highlight of 100 days: %+v", got)
	}
	if got := DeletionOf(time.Time{}, ago(3), now); got != (Deletion{}) {
		t.Errorf("without a start: %+v", got)
	}
}

func TestStillGrowing(t *testing.T) {
	// Real answers of 2026-12-23: a running broadcast ends "now", a finished one
	// ended when its stream did.
	now := time.Unix(1798036118, 0)
	for name, test := range map[string]struct {
		started int64
		length  time.Duration
		want    bool
	}{
		"running":                 {1798021359, 14750 * time.Second, true},
		"finished a week ago":     {1797447320, 5436 * time.Second, false},
		"ended ten minutes ago":   {now.Unix() - 4200, time.Hour, true},
		"ended a quarter ago":     {now.Unix() - 4500, time.Hour, false},
		"the site's clock is off": {now.Unix() - 3000, time.Hour, true},
		"length unknown":          {now.Unix() - 60, 0, false},
	} {
		if got := StillGrowing(time.Unix(test.started, 0), test.length, now); got != test.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if StillGrowing(time.Time{}, time.Hour, now) {
		t.Error("nothing can be said without a start")
	}
}
