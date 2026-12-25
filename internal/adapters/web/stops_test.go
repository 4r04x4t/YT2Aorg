package web

import (
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
)

func TestNoticesNameTheirReasons(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	waiting := newNoticeView(app.Notice{Code: app.NoticeWaiting, Count: 2, Reasons: []string{"session_rests"}, Until: until})
	if at, ok := waiting.Params["time"].(*time.Time); !ok || !at.Equal(until) || !slices.Equal(waiting.Params["reasons"].([]string), []string{"session_rests"}) {
		t.Errorf("waiting = %+v", waiting)
	}
	blocked := newNoticeView(app.Notice{Code: app.NoticeBlocked, Count: 1, Reasons: []string{"unavailable", "space"}})
	wantEqual(t, "reasons", len(blocked.Params["reasons"].([]string)), 2)
	spam := newNoticeView(app.Notice{Code: app.ArchiveSpamKind, Name: "job-9"})
	wantEqual(t, "name", spam.Params["name"].(string), "job-9")
}
