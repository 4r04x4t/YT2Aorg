package ytdlp

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// newTestSource is a source without a process whose gate is open.
func newTestSource(t *testing.T) *liveSource {
	t.Helper()
	ledger, _, err := openLiveLedger(t.TempDir(), "video")
	if err != nil {
		t.Fatal(err)
	}
	return &liveSource{
		rec: &liveRecorder{limits: quickLimits()}, gate: &liveGate{ledger: ledger, limit: 1},
		start: true, numbered: true,
	}
}

// Fragment 16 arrives before yt-dlp could be stopped because of 11 to 15.
func TestSpoolStopsBeforeRefusedFragments(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		next   int // the first fragment that is there
		rounds int // that ended at the same place before
		want   error
		media  string
	}{
		"few missing":       {next: 15, media: "15 16 "},
		"many missing":      {next: 16, want: errLiveRefused},
		"asked again twice": {next: 16, rounds: 2, want: errLiveAgain},
	} {
		source := newTestSource(t)
		source.hole = liveHole{first: 11, rounds: tc.rounds}
		watch := newTestWatch()
		run := &spoolRun{source: source, process: &liveProcess{dir: t.TempDir(), watch: watch}, done: 10, exited: make(chan struct{})}
		close(run.exited)
		for number := tc.next; number <= 16; number++ {
			if err := os.WriteFile(run.path(number), []byte(strconv.Itoa(number)+" "), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var media strings.Builder
		reason, err := run.forward(t.Context(), &media)
		if err != nil || !errors.Is(reason, tc.want) || media.String() != tc.media {
			t.Errorf("%s: handed over %q, %v, %v, want %q, %v", name, media.String(), reason, err, tc.media, tc.want)
		}
	}
}

// The same without files: what is still in the pipe has no number.
func TestRelayStopsAfterRefusedFragments(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		missing  int
		numbered bool
		want     string
	}{
		"few missing":       {missing: 4, numbered: true, want: "media"},
		"many missing":      {missing: 5, numbered: true},
		"cannot be rewound": {missing: 5, want: "media"},
	} {
		source, watch := newTestSource(t), newTestWatch()
		source.numbered = tc.numbered
		watch.miss(11, 10+tc.missing, 403)
		var media strings.Builder
		process := &liveProcess{watch: watch, kill: func() {}}
		reason, err := source.relay(t.Context(), process, strings.NewReader("media"), &media)
		if err != nil || media.String() != tc.want || (reason != nil) != (tc.want == "") {
			t.Errorf("%s: relayed %q, %v, %v", name, media.String(), reason, err)
		}
		if tc.want == "" && watch.notes.hole.Load() != 11 {
			t.Errorf("%s: missing from %d, want 11", name, watch.notes.hole.Load())
		}
		if err := watch.failure(New(Options{}), nil, reason, domain.FetchOptions{}); tc.want == "" && !errors.Is(err, errLiveRefused) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
}

// The system reads a large directory in pieces. A fragment that gets its final
// name between two of them can be left out although a later one is listed. It
// must not be taken for missing: it would be lost, because the files before the
// last fragment handed over are deleted.
func TestSpoolFindsFragmentsThatTheListingLacks(t *testing.T) {
	t.Parallel()
	run := &spoolRun{process: &liveProcess{dir: t.TempDir()}, done: 2}
	create := func(numbers ...int) {
		t.Helper()
		for _, number := range numbers {
			if err := os.WriteFile(run.path(number), []byte("media"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	create(1, 2, 5, 9)
	entries, err := os.ReadDir(run.process.dir)
	if err != nil {
		t.Fatal(err)
	}
	create(3, 4, 7, 10) // too late for the listing; 6 and 8 are really missing
	for _, want := range [][]int{{3, 4, 5, 7, 9}, {10}} {
		got, err := run.waiting(entries, false)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("after fragment %d: %v, %v, want %v", run.done, got, err, want)
		}
		run.done = got[len(got)-1]
		if entries, err = os.ReadDir(run.process.dir); err != nil {
			t.Fatal(err)
		}
	}
	// Only the newest fragment stays, because yt-dlp may still read it.
	if got, err := run.waiting(entries, false); err != nil || len(got) != 0 {
		t.Errorf("at the end: %v, %v", got, err)
	}
	left, err := os.ReadDir(run.process.dir)
	if err != nil || len(left) != 1 || left[0].Name() != spoolFragment+"10" {
		t.Errorf("files left: %v, %v", left, err)
	}
}
