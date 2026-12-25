//go:build journeys && linux

package journeys

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // the ledger of the server
)

// The functions in this file look at the items of Twitch videos and streams. They
// compare every picture, every second of sound and every message of the chat with
// what the channel showed.

func (b *twitchBroadcast) name() string { return fmt.Sprintf("v%d", b.id) }

// checkBroadcast fails the journey unless the item of a past broadcast holds the
// whole broadcast. An item with several files was recorded while the broadcast
// ran.
func (w *world) checkBroadcast(b *twitchBroadcast) {
	w.t.Helper()
	identifier := "twitch-vod-" + b.name()
	if err := w.broadcastError(identifier, b); err != nil {
		w.t.Errorf("%s: %v", identifier, err)
	}
}

func (w *world) broadcastError(identifier string, b *twitchBroadcast) error {
	w.t.Helper()
	w.archive.mu.Lock()
	defer w.archive.mu.Unlock()
	found := w.archive.items[identifier]
	if found == nil {
		return fmt.Errorf("archive.org has no item %s", identifier)
	}
	found.checkPrivate(w)
	parts, err := w.uploadedParts(found)
	if err != nil {
		return err
	}
	problems := []error{showsFilm(parts, pictures(b.shows), repeatLimit), found.unverified()}
	for key, want := range map[string]string{
		"title": twitchTitle, "creator": twitchName, "date": b.started.UTC().Format(time.DateOnly), "originalurl": twitchVideoURL(b.id),
		"channel": twitchAddress, "mediatype": "movies",
	} {
		if got := strings.Join(found.metadata[key], "|"); got != want {
			problems = append(problems, fmt.Errorf("metadata %s = %q, want %q", key, got, want))
		}
	}
	return errors.Join(append(problems, chatError(found, b))...)
}

// uploadedParts writes the media files of an item to the disk, in the order in
// which archive.org plays them.
func (w *world) uploadedParts(found *item) ([]string, error) {
	names := slices.DeleteFunc(found.names(), func(name string) bool { return !isMedia(name) })
	slices.Sort(names)
	var parts []string
	for _, name := range names {
		path, err := playable(w, found.file(name))
		if err != nil {
			return nil, err
		}
		parts = append(parts, path)
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("there is no video, only %v", found.names())
	}
	return parts, nil
}

// chatError compares the chat of an item with the messages of the broadcast: the
// file holds each one as Twitch sent it, in order, and the page shows it.
func chatError(found *item, b *twitchBroadcast) error {
	raw, page := found.file(b.name()+".live_chat.json"), found.file(b.name()+".live_chat.html")
	if b.messages == 0 {
		if raw != nil || page != nil {
			return errors.New("there is a chat although nobody wrote anything")
		}
		return nil
	}
	if raw == nil || page == nil {
		return fmt.Errorf("the chat or its page is missing: %v", found.names())
	}
	lines := strings.Split(strings.TrimSpace(string(raw.body)), "\n")
	if len(lines) != b.messages {
		return fmt.Errorf("the chat has %d of %d messages", len(lines), b.messages)
	}
	for number, line := range lines {
		var got, want any
		sent, err := json.Marshal(b.message(number))
		if err := errors.Join(err, json.Unmarshal(sent, &want), json.Unmarshal([]byte(line), &got)); err != nil {
			return fmt.Errorf("message %d: %w", number, err)
		}
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("message %d is %s, Twitch sent %s", number, line, sent)
		}
		if words := html.EscapeString(b.words(number)); strings.Count(string(page.body), words) != 1 {
			return fmt.Errorf("the page shows %q %d times", words, strings.Count(string(page.body), words))
		}
	}
	return nil
}

// twitchReport is the file <number of the stream>.recording.json.
type twitchReport struct {
	Started     time.Time   `json:"stream_started_at"`
	Captured    time.Time   `json:"first_captured_at"`
	FromStart   bool        `json:"from_start"`
	Advertising string      `json:"advertising"`
	Gaps        []twitchGap `json:"gaps"`
	End         string      `json:"end"`
	Last        time.Time   `json:"last_captured_at"`
}

type twitchGap struct {
	At     float64 `json:"at_seconds"`
	Length float64 `json:"length_seconds"`
	Reason string  `json:"reason"`
}

// checkDirect fails the journey unless the item of a stream that Twitch did not
// keep holds these ranges of pieces, and says what is missing. near is how exact
// the times of the gaps have to be, in seconds.
func (w *world) checkDirect(b *twitchBroadcast, near float64, shown ...span) {
	w.t.Helper()
	identifier := "twitch-stream-" + b.stream
	if err := w.directError(identifier, b, near, shown); err != nil {
		w.t.Errorf("%s: %v", identifier, err)
	}
}

func (w *world) directError(identifier string, b *twitchBroadcast, near float64, shown []span) error {
	w.archive.mu.Lock()
	defer w.archive.mu.Unlock()
	found := w.archive.items[identifier]
	if found == nil {
		return fmt.Errorf("archive.org has no item %s", identifier)
	}
	found.checkPrivate(w)
	parts, err := w.uploadedParts(found)
	if err != nil {
		return err
	}
	problems := []error{showsFilm(parts, pictures(shown...), repeatLimit), found.unverified()}
	for key, want := range map[string]string{
		"title": twitchTitle, "creator": twitchName, "originalurl": twitchAddress + "?stream=" + b.stream, "channel": twitchAddress,
	} {
		if got := strings.Join(found.metadata[key], "|"); got != want {
			problems = append(problems, fmt.Errorf("metadata %s = %q, want %q", key, got, want))
		}
	}
	const missing = " are missing, because Twitch keeps no public past broadcast of it."
	if notes := strings.Join(found.metadata["notes"], " "); !strings.Contains(notes, "Recorded while it was live, from ") || !strings.Contains(notes, missing) {
		problems = append(problems, fmt.Errorf("the item does not say that the beginning is missing: %q", notes))
	}
	// Without its info.json the item counts as a recording that was cut off.
	problems = append(problems, streamInfoError(found.file(b.stream+".info.json"), b))
	return errors.Join(append(problems, reportError(found.file(b.stream+".recording.json"), b, near, shown))...)
}

func streamInfoError(file *storedFile, b *twitchBroadcast) error {
	if file == nil {
		return errors.New("the recording has no info.json")
	}
	var info struct{ ID, Extractor string }
	if err := json.Unmarshal(file.body, &info); err != nil || info.ID != b.stream || info.Extractor != "twitch:stream" {
		return fmt.Errorf("the info.json is about %s %s, %v", info.Extractor, info.ID, err)
	}
	return nil
}

func reportError(file *storedFile, b *twitchBroadcast, near float64, shown []span) error {
	if file == nil {
		return errors.New("there is no report about the recording")
	}
	var report twitchReport
	if err := json.Unmarshal(file.body, &report); err != nil {
		return err
	}
	var want []twitchGap
	for i := 1; i < len(shown); i++ {
		want = append(want, twitchGap{
			At: float64((shown[i-1].to - shown[0].from) * twitchPiece), Length: float64((shown[i].from - shown[i-1].to) * twitchPiece),
		})
	}
	same := slices.EqualFunc(report.Gaps, want, func(a, b twitchGap) bool {
		return math.Abs(a.At-b.At) <= near && math.Abs(a.Length-b.Length) <= near && a.Reason != ""
	})
	if end := map[bool]string{true: "recorded", false: "missing"}[shown[len(shown)-1].to == b.shows.to]; report.End != end {
		return fmt.Errorf("the report says that the end is %q, want %q", report.End, end)
	}
	if length := time.Duration((shown[len(shown)-1].to-shown[0].from)*twitchPiece) * time.Second; (report.Last.Sub(report.Captured) - length).Abs() > 2*time.Second {
		return fmt.Errorf("the report says that the last media was from %s, %s after the first; want %s", report.Last, report.Last.Sub(report.Captured), length)
	}
	if !same || report.FromStart || report.Advertising != "removed" || report.Started.Unix() != b.started.Unix() || report.Captured.Before(report.Started) {
		return fmt.Errorf("the report says %s\nwant gaps like %+v", file.body, want)
	}
	return nil
}

// passTime makes every waiting job due. Nobody can wait half an hour for a test,
// and the program has no setting for that pause. The server must not run.
func (w *world) passTime() {
	w.t.Helper()
	path := filepath.Join(w.home, ".local", "share", "yt2aorg", "jobs.sqlite")
	if _, err := os.Stat(path); err != nil {
		w.t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		w.t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE jobs SET not_before = '' WHERE state = 'queued'`)
	if err := errors.Join(err, db.Close()); err != nil {
		w.t.Fatal(err)
	}
}

// uploadOrder lists the uploaded files with an ending in the order of their
// upload.
func (w *world) uploadOrder(ending string) []string {
	var names []string
	for _, line := range w.archive.history() {
		_, put, ok := strings.Cut(line, "PUT ")
		if path, _, accepted := strings.Cut(put, " -> 200"); ok && accepted && filepath.Ext(path) == ending {
			names = append(names, filepath.Base(path))
		}
	}
	return names
}

// listed is a line of `yt2aorg jobs list`.
type listed struct{ id, state string }

// jobsByAddress returns the newest job of every address.
func (w *world) jobsByAddress() map[string]listed {
	w.t.Helper()
	jobs := map[string]listed{}
	for line := range strings.Lines(w.must(0, "jobs", "list")) {
		if columns := strings.Split(strings.TrimSpace(line), "\t"); len(columns) == 5 && strings.HasPrefix(columns[4], "https://") {
			if address := columns[4]; jobs[address].id == "" {
				jobs[address] = listed{id: columns[0], state: columns[1]}
			}
		}
	}
	return jobs
}

// waitForStates waits until the jobs of these addresses are in these states.
func (w *world) waitForStates(limit time.Duration, want map[string]string) {
	w.t.Helper()
	w.eventually(limit, "the end of the jobs", func() error {
		jobs := w.jobsByAddress()
		for _, address := range slices.Sorted(maps.Keys(want)) {
			if jobs[address].state != want[address] {
				return fmt.Errorf("the job of %s is %q, want %q; all: %v", address, jobs[address].state, want[address], jobs)
			}
		}
		return nil
	})
}

// showJob returns what `jobs show` says about the job of an address.
func (w *world) showJob(address string) string {
	w.t.Helper()
	jobs := w.jobsByAddress()
	if jobs[address].id == "" {
		w.t.Fatalf("there is no job of %s: %v", address, jobs)
	}
	return w.must(0, "jobs", "show", jobs[address].id)
}
