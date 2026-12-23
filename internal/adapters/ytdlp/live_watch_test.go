package ytdlp

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func newTestWatch() *liveWatch {
	return &liveWatch{notes: &liveNotes{}, stop: func() {}, limit: liveSkipLimit, tail: tailBuffer{limit: 1 << 10}}
}

// miss reports fragments that yt-dlp could not get.
func (w *liveWatch) miss(from, to, status int) {
	for number := from; number <= to; number++ {
		w.line(fmt.Sprintf("[download] Got error: HTTP Error %d: No. Retrying fragment %d (1/1)...", status, number))
		w.line(fmt.Sprintf("[download] fragment not found; Skipping fragment %d ...", number))
	}
}

func TestLiveWatchSeparatesErrorsFromWarnings(t *testing.T) {
	t.Parallel()
	fetch := domain.FetchOptions{Proxy: "http://user:proxy-secret@proxy.test"} //nolint:gosec // G101: marker for this test
	watch := func(lines ...string) *liveWatch {
		w := newTestWatch()
		for _, line := range lines {
			w.line(line)
		}
		return w
	}
	runner, exit := New(Options{}), errors.New("exit status 1")
	if err := watch("WARNING: HTTP Error 403: Forbidden").failure(runner, nil, nil, fetch); err != nil {
		t.Errorf("normal end = %v", err)
	}
	var failure *liveSourceError
	err := watch("[download] Got error: HTTP Error 403: Forbidden", "Traceback via proxy-secret").failure(runner, exit, nil, fetch)
	if !errors.As(err, &failure) || errors.Is(failure, domain.ErrBotCheck) || !errors.Is(failure.hint, domain.ErrBotCheck) {
		t.Errorf("crash = %v, hint = %v", err, failure.hint)
	}
	if strings.Contains(err.Error()+failure.hint.Error(), "proxy-secret") {
		t.Errorf("secret in %v", err)
	}
	err = watch("ERROR: Private video").failure(runner, exit, nil, fetch)
	if !errors.Is(err, domain.ErrUnavailable) || !isFinal(err) {
		t.Errorf("private video = %v", err)
	}
}

func TestLiveWatchCountsMissingFragments(t *testing.T) {
	t.Parallel()
	stopped := 0
	w := newTestWatch()
	w.stop = func() { stopped++ }
	w.miss(11, 14, 404)
	w.delivered(10) // it had waited for its turn
	if hole := w.notes.hole.Load(); hole != 11 {
		t.Errorf("the missing fragments begin at %d, want 11", hole)
	}
	w.delivered(15)
	w.miss(16, 16, 404)
	w.delivered(0)
	if stopped != 0 || !w.notes.skipped.Load() || w.notes.hole.Load() != 0 {
		t.Errorf("single missing fragments: stopped %d times, still missing from %d", stopped, w.notes.hole.Load())
	}
	w.miss(20, 20+liveSkipLimit, 404)
	err := w.failure(New(Options{}), errors.New("exit status 1"), nil, domain.FetchOptions{})
	if stopped != 1 || !errors.Is(err, errLiveRefused) {
		t.Errorf("stopped %d times, error = %v", stopped, err)
	}
}

// While the caller is behind, fragments wait on disk and nobody reports them as
// delivered. Single missing ones between them are still not in a row.
func TestLiveWatchKnowsWhatIsInARow(t *testing.T) {
	t.Parallel()
	w := newTestWatch()
	for number := 10; number < 100; number += 10 {
		w.miss(number, number, 404)
	}
	if w.refused || w.notes.hole.Load() != 90 {
		t.Errorf("refused = %t, missing from %d, want only fragment 90", w.refused, w.notes.hole.Load())
	}
	w.miss(91, 94, 404)
	if !w.refused || w.notes.hole.Load() != 90 {
		t.Errorf("refused = %t, missing from %d, want five from 90 on", w.refused, w.notes.hole.Load())
	}
}

// yt-dlp ends normally after missing fragments, whatever the reason was.
func TestLiveWatchDoesNotTrustAnEndWithMissingFragments(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		count, status int
		pass          bool
		reason, want  error
	}{
		"with the first address": {count: 3, status: 404, want: errLiveRefused},
		"silent":                 {count: 3, status: 404, pass: true, reason: errLiveSilent, want: errLiveRefused},
		"few refused":            {count: 3, status: 403, pass: true},
		"many refused":           {count: 20, status: 403, pass: true, want: errLiveRefused},
		"many gone":              {count: 20, status: 404, pass: true},
	} {
		w := newTestWatch()
		w.pass, w.limit = tc.pass, 100
		w.miss(1, tc.count, tc.status)
		if err := w.failure(New(Options{}), nil, tc.reason, domain.FetchOptions{}); !errors.Is(err, tc.want) || tc.want == nil && err != nil {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
}
