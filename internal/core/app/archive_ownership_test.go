package app

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

var ownershipNow = time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)

// ownershipProof is a job that was about to send info.json, thumbnail and video
// an hour ago; the archive confirmed the first two.
func ownershipProof(change func(*domain.UploadJournal)) *UploadProof {
	at := ownershipNow.Add(-time.Hour)
	journal := domain.UploadJournal{
		Identifier: "item", Names: []string{"v.info.json", "v.description", "v.webp", "v.webm"},
		Files: []domain.SentFile{
			{Name: "v.info.json", Size: 10, MD5: "aa", At: at, Accepted: true},
			{Name: "v.description", Size: 5, MD5: "dd", At: at, Accepted: true},
			{Name: "v.webp", Size: 7, MD5: "bb", At: at, Accepted: true},
			{Name: "v.webm", Size: 99, MD5: "cc", At: at},
		},
	}
	if change != nil {
		change(&journal)
	}
	return &UploadProof{Journal: journal, Now: func() time.Time { return ownershipNow }}
}

func archived(name string, size int64, md5 string) domain.ArchivedFile {
	return domain.ArchivedFile{Name: name, Size: size, MD5: md5}
}

func existingWith(files ...domain.ArchivedFile) domain.ExistingItem {
	item := domain.ExistingItem{Identifier: "item", Originals: files, Files: []string{"item_meta.xml"}}
	for _, file := range files {
		item.Files = append(item.Files, file.Name)
		item.HasMedia = item.HasMedia || domain.IsMediaFile(file.Name)
	}
	return item
}

func TestRecogniseItem(t *testing.T) {
	t.Parallel()
	info, text := archived("v.info.json", 10, "AA"), archived("v.description", 5, "dd")
	image, video := archived("v.webp", 7, "bb"), archived("v.webm", 99, "cc")
	const own, pending, foreign, unlisted = "own", "pending", "foreign", "unlisted"
	forget := func(*domain.UploadJournal) {}
	long := func(j *domain.UploadJournal) {
		for i := range j.Files {
			j.Files[i].At = ownershipNow.Add(-listingGrace)
		}
	}
	lost := func(j *domain.UploadJournal) {
		for i := range j.Files {
			j.Files[i].Accepted = false
		}
	}
	for _, tt := range []struct {
		name     string
		change   func(*domain.UploadJournal)
		files    []domain.ArchivedFile
		want     string
		complete bool
	}{
		{"everything there", nil, []domain.ArchivedFile{info, text, image, video}, own, true},
		{"video missing", nil, []domain.ArchivedFile{info, text, image}, own, false},
		{"unconfirmed files missing", lost, []domain.ArchivedFile{info}, own, false},
		{"confirmed file not listed yet", nil, []domain.ArchivedFile{info, text}, pending, false},
		{"confirmed file never listed", long, []domain.ArchivedFile{info, text}, unlisted, false},
		{"checksum not known yet", nil, []domain.ArchivedFile{info, text, image, archived("v.webm", 0, "")}, pending, false},
		{"checksum never known", long, []domain.ArchivedFile{info, text, image, archived("v.webm", 0, "")}, foreign, false},
		{"checksum not known yet after a retry", func(j *domain.UploadJournal) { j.Files[3].At = time.Time{} },
			[]domain.ArchivedFile{archived("v.info.json", 0, ""), text, image}, pending, false},
		{"only the item records", nil, nil, pending, false},
		{"only the item records after a day", long, nil, unlisted, false},
		// Everybody who archives this video has the same description.
		{"no proof of the owner", lost, []domain.ArchivedFile{text}, pending, false},
		{"no proof of the owner after a day", long, []domain.ArchivedFile{text, image}, unlisted, false},
		{"other content", nil, []domain.ArchivedFile{info, text, image, archived("v.webm", 99, "ee")}, foreign, false},
		{"other size", nil, []domain.ArchivedFile{info, text, image, archived("v.webm", 98, "cc")}, foreign, false},
		{"other info.json", nil, []domain.ArchivedFile{archived("v.info.json", 10, "ff"), text, image, video}, foreign, false},
		{"extra file", nil, []domain.ArchivedFile{info, text, image, video, archived("v.en.vtt", 3, "ee")}, foreign, false},
		{"extra file without checksum", nil, []domain.ArchivedFile{info, text, image, video, archived("v.en.vtt", 0, "")}, foreign, false},
		{"other item", func(j *domain.UploadJournal) { j.Identifier = "other" }, []domain.ArchivedFile{info, text, image, video}, foreign, false},
		{"empty journal", func(j *domain.UploadJournal) { *j = domain.UploadJournal{} }, []domain.ArchivedFile{info}, foreign, false},
		{"sent twice", func(j *domain.UploadJournal) {
			*j = j.Announce(domain.SentFile{Name: "v.info.json", Size: 11, MD5: "a2", At: ownershipNow})
		}, []domain.ArchivedFile{info, text, image, video}, own, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.change == nil {
				tt.change = forget
			}
			item, err := ownershipProof(tt.change).recognise(existingWith(tt.files...), domain.StreamsMux)
			if got := recognised(t, item, err); got != tt.want || got == own && item.complete != tt.complete {
				t.Fatalf("item is %s (%+v, %v), want %s complete=%t", got, item, err, tt.want, tt.complete)
			}
		})
	}
	var none *UploadProof
	if item, err := none.recognise(existingWith(info), domain.StreamsMux); item != nil || err != nil {
		t.Errorf("without a proof: %+v, %v", item, err)
	}
}

// recognised names what recognise said about an item: "own", "pending",
// "unlisted" or "foreign". A pending one must be asked about again soon.
func recognised(t *testing.T, item *ownItem, err error) string {
	t.Helper()
	var wait *UploadPendingError
	switch {
	case errors.As(err, &wait):
		if !wait.RetryAt.After(ownershipNow) || wait.RetryAt.After(ownershipNow.Add(maxListingWait)) {
			t.Errorf("retry at %s", wait.RetryAt)
		}
		return "pending"
	case errors.Is(err, domain.ErrUploadUnlisted):
		return "unlisted"
	case err != nil:
		t.Fatal(err)
	case item == nil:
		return "foreign"
	}
	return "own"
}

func TestSeparateStreamsNeedEveryMediaFile(t *testing.T) {
	t.Parallel()
	proof := ownershipProof(func(j *domain.UploadJournal) {
		j.Names = []string{"v.info.json", "v.f1.webm", "v.f2.m4a"}
		j.Files = []domain.SentFile{{Name: "v.info.json", Size: 1, MD5: "aa"}, {Name: "v.f1.webm", Size: 2, MD5: "bb"}}
	})
	existing := existingWith(archived("v.info.json", 1, "aa"), archived("v.f1.webm", 2, "bb"))
	item, err := proof.recognise(existing, domain.StreamsSeparate)
	if err != nil || item.playable() || item.complete {
		t.Fatalf("one of two streams: %+v, %v", item, err)
	}
	left, err := item.lacks([]domain.File{{Name: "v.info.json"}, {Name: "v.f1.webm"}, {Name: "v.f2.m4a"}})
	if err != nil || !slices.Equal(fileNames(left), []string{"v.info.json", "v.f2.m4a"}) {
		t.Fatalf("missing files = %v, %v", fileNames(left), err)
	}
	// The site now delivers another video stream: adding it would leave two.
	_, err = item.lacks([]domain.File{{Name: "v.info.json"}, {Name: "v.f9.mp4"}, {Name: "v.f2.m4a"}})
	if !errors.Is(err, domain.ErrOtherStreams) {
		t.Fatalf("other streams: %v", err)
	}
	// Without an audio-only stream the site delivers one file, and the item has it.
	left, err = item.lacks([]domain.File{{Name: "v.info.json"}, {Name: "v.en.vtt"}, {Name: "v.f1.webm"}})
	if err != nil || !slices.Equal(fileNames(left), []string{"v.en.vtt"}) {
		t.Fatalf("only one stream: %v, %v", fileNames(left), err)
	}
}

// The user declared the item their own, and the job has no record of it.
func TestClaimedItemWithoutJournal(t *testing.T) {
	t.Parallel()
	proof := &UploadProof{OwnItem: "item", Now: func() time.Time { return ownershipNow }}
	for name, tt := range map[string]struct {
		media    []string
		playable bool
	}{
		"nothing":          {},
		"the joined video": {media: []string{"v.webm"}, playable: true},
		"one stream":       {media: []string{"v.f137.mp4"}},
		"both streams":     {media: []string{"v.f137.mp4", "v.f140.m4a"}, playable: true},
	} {
		files := []domain.ArchivedFile{archived("v.f9.en.vtt", 1, "aa")}
		for _, media := range tt.media {
			files = append(files, archived(media, 2, ""))
		}
		for _, mode := range []domain.StreamMode{domain.StreamsMux, domain.StreamsSeparate} {
			item, err := proof.recognise(existingWith(files...), mode)
			if err != nil || item.playable() != tt.playable || item.complete {
				t.Errorf("%s, %s: %+v, %v", name, mode, item, err)
			}
		}
	}
}

// What the job sent to a claimed item is awaited like in an item of its own, but
// the files of somebody else do not matter there.
func TestClaimedItemWithJournal(t *testing.T) {
	t.Parallel()
	claimed := func() *UploadProof {
		proof := ownershipProof(nil)
		proof.OwnItem = "item"
		return proof
	}
	files := []domain.ArchivedFile{archived("v.info.json", 1, "other"), archived("extra.txt", 1, "ee"), archived("v.webp", 7, "")}
	var wait *UploadPendingError
	if _, err := claimed().recognise(existingWith(files...), domain.StreamsMux); !errors.As(err, &wait) {
		t.Fatalf("a confirmed file is not listed: %v", err)
	}
	files = append(files, archived("v.description", 5, "dd"))
	item, err := claimed().recognise(existingWith(files...), domain.StreamsMux)
	if err != nil || item == nil || item.complete || item.playable() {
		t.Fatalf("video missing: %+v, %v", item, err)
	}
	item, err = claimed().recognise(existingWith(append(files, archived("v.webm", 99, "cc"))...), domain.StreamsMux)
	if err != nil || item == nil || !item.complete {
		t.Fatalf("everything there: %+v, %v", item, err)
	}
	item, err = ownershipProof(nil).recognise(existingWith(files...), domain.StreamsMux)
	if item != nil || err != nil {
		t.Fatalf("not claimed: %+v, %v", item, err)
	}
}

func TestMissingFilesOfAnOwnItem(t *testing.T) {
	t.Parallel()
	download := []domain.File{{Name: "v.info.json"}, {Name: "v.description"}, {Name: "v.jpg"}, {Name: "v.en.vtt"}, {Name: "v.mp4"}}
	for _, tt := range []struct {
		name string
		item ownItem
		want []string
	}{
		{"no video: the new set replaces the side files",
			ownItem{uploaded: []string{"v.info.json", "v.description"}, listed: []string{"v.info.json", "v.description"}},
			[]string{"v.info.json", "v.description", "v.jpg", "v.en.vtt", "v.mp4"}},
		{"no video, thumbnail in another format",
			ownItem{uploaded: []string{"v.info.json", "v.webp"}, listed: []string{"v.info.json", "v.webp"}},
			[]string{"v.info.json", "v.description", "v.en.vtt", "v.mp4"}},
		{"video there: only what is missing",
			ownItem{uploaded: []string{"v.info.json", "v.webm"}, listed: []string{"v.info.json", "v.webm", "v.mp4"}, media: true},
			[]string{"v.description", "v.jpg", "v.en.vtt"}},
		{"nothing missing",
			ownItem{media: true, uploaded: []string{"v.info.json", "v.description", "v.webp", "v.en.vtt", "v.webm"},
				listed: []string{"v.info.json", "v.description", "v.webp", "v.en.vtt", "v.webm"}}, nil},
	} {
		left, err := tt.item.lacks(download)
		if err != nil || !slices.Equal(fileNames(left), tt.want) {
			t.Errorf("%s: %v, %v; want %v", tt.name, fileNames(left), err, tt.want)
		}
	}
}

// A second video in another container must not follow one that may still arrive.
func TestLateMediaIsAwaited(t *testing.T) {
	t.Parallel()
	proof := ownershipProof(func(j *domain.UploadJournal) { j.Files[3].At = ownershipNow.Add(-time.Minute) })
	var wait *UploadPendingError
	if err := proof.awaitMedia([]domain.File{{Name: "v.mp4"}}); !errors.As(err, &wait) ||
		!wait.RetryAt.Equal(ownershipNow.Add(answerGrace-time.Minute)) {
		t.Fatalf("other container: %v", err)
	}
	for name, files := range map[string][]domain.File{
		"same name": {{Name: "v.webm"}}, "side files only": {{Name: "v.en.vtt"}},
	} {
		if err := proof.awaitMedia(files); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	proof = ownershipProof(func(j *domain.UploadJournal) { j.Files[3].At = ownershipNow.Add(-answerGrace) })
	if err := proof.awaitMedia([]domain.File{{Name: "v.mp4"}}); err != nil {
		t.Errorf("after the grace period: %v", err)
	}
}

func TestUnlistedItemIsAwaitedOnlyAfterAConfirmedUpload(t *testing.T) {
	t.Parallel()
	var none *UploadProof
	unconfirmed := ownershipProof(func(j *domain.UploadJournal) {
		j.Files = []domain.SentFile{{Name: "v.info.json", At: ownershipNow}}
	})
	for name, err := range map[string]error{
		"no proof": none.awaitListing("item"), "other item": ownershipProof(nil).awaitListing("other"),
		"unconfirmed": unconfirmed.awaitListing("item"),
	} {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	var wait *UploadPendingError
	if err := ownershipProof(nil).awaitListing("item"); !errors.As(err, &wait) {
		t.Errorf("confirmed: %v", err)
	}
}

func fileNames(files []domain.File) []string {
	var names []string
	for _, file := range files {
		names = append(names, file.Name)
	}
	return names
}

// The claimed item may be one that the search found under another identifier.
// It holds the video already, so a second item must not be created.
func TestClaimedItemElsewhereIsNotDuplicated(t *testing.T) {
	t.Parallel()
	for _, media := range []bool{true, false} {
		e := newEnv()
		e.archive.existing["youtube-aaaaaaaaaaa"] = domain.ExistingItem{Identifier: "elsewhere", HasMedia: media}
		report, err := e.archiver(t).Archive(t.Context(), videoURL, Options{
			UnverifiedItemIdentifier: "elsewhere", Proof: &UploadProof{OwnItem: "elsewhere", Now: time.Now},
		})
		if err != nil {
			t.Fatal(err)
		}
		want, kind := StatusSkipped, domain.ErrAlreadyArchived
		if !media {
			want, kind = StatusBlocked, domain.ErrIncompleteItem
		}
		if result := report.Results[0]; result.Status != want || !errors.Is(result.Err, kind) || len(e.archive.uploaded) != 0 {
			t.Errorf("media=%t: %+v, uploads = %d", media, result, len(e.archive.uploaded))
		}
	}
}
