package domain

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestUploadJournalIsAValue(t *testing.T) {
	at := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	first := UploadJournal{Identifier: "item"}.Announce(SentFile{Name: "a", Size: 1, MD5: "aa", At: at})
	accepted := first.Accept()
	second := accepted.Announce(SentFile{Name: "b", Size: 2, MD5: "bb", At: at})
	if len(first.Files) != 1 || first.Files[0].Accepted || !accepted.Files[0].Accepted || len(second.Files) != 2 {
		t.Fatalf("first=%+v accepted=%+v second=%+v", first, accepted, second)
	}
	if second.Files[1].Accepted || !second.Holds("a", 1, "AA") || second.Holds("a", 2, "aa") ||
		second.Holds("b", 2, "aa") || !second.Mentions("b") || second.Mentions("c") {
		t.Fatalf("journal = %+v", second)
	}
	// The same file sent again is one entry, which is not confirmed yet.
	again := second.Announce(SentFile{Name: "a", Size: 1, MD5: "AA", At: at.Add(time.Hour)})
	if len(again.Files) != 2 || again.Files[1].Name != "a" || again.Files[1].Accepted {
		t.Fatalf("sent again: %+v", again)
	}
	if empty := (UploadJournal{}).Accept(); len(empty.Files) != 0 {
		t.Fatalf("accepted nothing: %+v", empty)
	}
}

func TestUploadJournalKnowsWhenEverythingWasSent(t *testing.T) {
	journal := UploadJournal{Identifier: "item"}
	if journal.Delivered() {
		t.Error("nothing was sent yet")
	}
	journal = journal.Announce(SentFile{Name: "a"}).Accept().Announce(SentFile{Name: "b"})
	if journal.Delivered() || !journal.Accept().Delivered() {
		t.Errorf("journal = %+v", journal)
	}
}

func TestUploadJournalObservesTheItem(t *testing.T) {
	now := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	at := now.Add(-time.Hour)
	journal := UploadJournal{Identifier: "item", Files: []SentFile{
		{Name: "a", Size: 1, MD5: "aa", At: at}, {Name: "b", Size: 2, MD5: "bb", At: now.Add(time.Hour)},
		{Name: "c", Size: 3, MD5: "cc", At: at},
	}}
	// The archive has not measured c yet, so it may be somebody else's.
	files := []ArchivedFile{{Name: "a", Size: 1, MD5: "AA"}, {Name: "c"}, {Name: "d", Size: 1, MD5: "aa"}}
	seen, changed := journal.Observe(files, now)
	want := []SentFile{
		{Name: "a", Size: 1, MD5: "aa", At: at, Listed: true}, {Name: "b", Size: 2, MD5: "bb", At: now},
		{Name: "c", Size: 3, MD5: "cc", At: at},
	}
	if !changed || !reflect.DeepEqual(seen.Files, want) || journal.Files[0].Listed {
		t.Fatalf("changed=%t: %+v", changed, seen.Files)
	}
	if again, changed := seen.Observe(files, now); changed || !reflect.DeepEqual(again, seen) {
		t.Errorf("a second look changed something: %+v", again.Files)
	}
	want[0].At = time.Time{}
	if retried := seen.Retried(false); !reflect.DeepEqual(retried.Files, want) || seen.Files[0].At.IsZero() {
		t.Errorf("retried: %+v", retried.Files)
	}
	want[1].At, want[2].At = time.Time{}, time.Time{}
	if retried := seen.Retried(true); !reflect.DeepEqual(retried.Files, want) {
		t.Errorf("retried after it was done: %+v", retried.Files)
	}
}

func TestUploadJournalIsBounded(t *testing.T) {
	at := time.Date(2026, 12, 23, 9, 0, 0, 123456789, time.UTC)
	journal := UploadJournal{Identifier: "youtube-aaaaaaaaaaa"}
	for i := range maxJournalFiles + 5 {
		name := fmt.Sprintf("v.%d.vtt", i)
		journal.Names = append(journal.Names, "aaaaaaaaaaa."+name)
		journal = journal.Accept().Announce(SentFile{Name: name, Size: 1 << 30, MD5: "0123456789abcdef0123456789abcdef", At: at, Listed: true})
	}
	if raw, err := json.Marshal(journal); err != nil || len(raw) > 100_000 {
		t.Fatalf("a full journal has %d bytes, %v", len(raw), err)
	}
	if len(journal.Files) != maxJournalFiles || journal.Mentions("v.4.vtt") || !journal.Mentions("v.5.vtt") {
		t.Fatalf("%d entries, first %+v", len(journal.Files), journal.Files[0])
	}
}

func TestJobOptionsKeepTheUploadEvidence(t *testing.T) {
	at := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	journal := UploadJournal{Identifier: "item", Names: []string{"a"}, Files: []SentFile{{Name: "a", Size: 1, MD5: "aa", At: at, Accepted: true}}}
	raw, err := json.Marshal(JobOptions{Upload: &journal, OwnItem: "item"}.Durable())
	if err != nil {
		t.Fatal(err)
	}
	var options JobOptions
	if err := json.Unmarshal(raw, &options); err != nil || options.OwnItem != "item" || !reflect.DeepEqual(options.Upload, &journal) {
		t.Fatalf("options = %+v, %v", options, err)
	}
	if raw, err = json.Marshal(JobOptions{}); err != nil || string(raw) != `{"fetch":{}}` {
		t.Fatalf("options without an upload = %s, %v", raw, err)
	}
}

func TestIsMediaFile(t *testing.T) {
	for name, want := range map[string]bool{
		"a.webm": true, "a.MP4": true, "a.f140.m4a": true, "a.opus": true,
		"a.info.json": false, "a.webp": false, "a.en.vtt": false, "a.live_chat.json": false, "webm": false,
	} {
		if IsMediaFile(name) != want {
			t.Errorf("IsMediaFile(%q) = %t", name, !want)
		}
	}
}
