package app

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func originals(names ...string) domain.ExistingItem {
	item := domain.ExistingItem{Identifier: "youtube-aaaaaaaaaaa", HasMedia: true}
	for _, name := range names {
		item.Files = append(item.Files, "aaaaaaaaaaa"+name)
		item.Originals = append(item.Originals, domain.ArchivedFile{Name: "aaaaaaaaaaa" + name, Size: 1, MD5: "x"})
	}
	return item
}

// An item can hold a video file and still not hold the video.
func TestPartOfAVideoIsNotTheArchivedVideo(t *testing.T) {
	for name, tc := range map[string]struct {
		item    domain.ExistingItem
		streams int
		want    error
		looks   int // at the page of the video
	}{
		"parts of a recording":        {originals("-000001.mkv", "-000002.mkv"), 2, domain.ErrPartialItem, 0},
		"a whole recording":           {originals("-000001.mkv", ".info.json"), 2, domain.ErrAlreadyArchived, 0},
		"an ID that ends in a number": {originals("-000001.mkv", ".mp4"), 2, domain.ErrAlreadyArchived, 0},
		"one of two streams":          {originals(".f137.mp4", ".info.json"), 2, domain.ErrPartialItem, 1},
		"the only stream":             {originals(".f22.mp4", ".info.json"), 1, domain.ErrAlreadyArchived, 1},
		"both streams":                {originals(".f137.mp4", ".f140.m4a", ".info.json"), 2, domain.ErrAlreadyArchived, 0},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv()
			info := e.resolver.infos[videoURL]
			info.RequestedFormats = make([]domain.Format, tc.streams)
			e.resolver.infos[videoURL] = info
			e.archive.existing[tc.item.Identifier] = tc.item
			report, err := e.archiver(t).ArchiveMany(t.Context(), []string{videoURL}, Options{Collection: "c", FillIncomplete: true})
			if err != nil {
				t.Fatal(err)
			}
			result := report.Results[0]
			want := StatusSkipped
			if errors.Is(tc.want, domain.ErrPartialItem) {
				want = StatusBlocked
			}
			if result.Status != want || !errors.Is(result.Err, tc.want) || result.ItemURL == "" {
				t.Errorf("result = %+v, want %s, %v", result, want, tc.want)
			}
			if len(e.resolver.probed) != tc.looks || len(e.downloader.downloaded) != 0 || len(e.archive.uploaded) != 0 {
				t.Errorf("%d looks, %d downloads, %d uploads", len(e.resolver.probed), len(e.downloader.downloaded), len(e.archive.uploaded))
			}
		})
	}
}

// addAgain adds the link of the recovery's video once more, as a user does whose
// job has failed.
func (r *recovery) addAgain() domain.Job {
	r.t.Helper()
	w := r.worker()
	jobs, err := JobSubmitter{Store: w.store, Resolver: noSite{r.t}, Archived: ArchivedVideos{Archive: w.archiver.Store, Items: recoveryItems{}}}.
		Submit(r.t.Context(), []string{videoURL}, Options{Collection: "tests"}, 0, 0)
	if err != nil || len(jobs) != 1 {
		r.t.Fatalf("jobs = %+v, %v", jobs, err)
	}
	return jobs[0]
}

func TestSubmitNamesTheJobThatWasCutOff(t *testing.T) {
	failed := func(t *testing.T) *recovery {
		r := newRecovery(t)
		r.separateStreams()
		r.site.configure(func(s *archiveSite) {
			s.onPut = func(w http.ResponseWriter, _ *http.Request, _, name string) bool {
				if strings.HasSuffix(name, ".f2.m4a") {
					http.Error(w, "<Error><Code>InternalError</Code></Error>", http.StatusInternalServerError)
					return true
				}
				return false
			}
		})
		if job := r.settle(); job.State != domain.JobFailed {
			t.Fatalf("job = %s, %s", job.State, job.ErrorKind)
		}
		return r
	}
	t.Run("the sound is missing", func(t *testing.T) {
		r := failed(t)
		if job := r.addAgain(); job.ID != r.job.ID || job.State != domain.JobFailed || !job.Existing {
			t.Fatalf("job = %+v", job)
		}
		// What the answer advises completes the item.
		r.site.configure(func(s *archiveSite) { s.onPut = nil })
		store := r.openStore()
		if err := errors.Join(store.Retry(t.Context(), r.job.ID, r.cfg.Clock), store.Close()); err != nil {
			t.Fatal(err)
		}
		r.requireArchived(r.settle())
		if job := r.addAgain(); job.ID != "" || job.State != domain.JobSkipped {
			t.Errorf("job = %+v", job)
		}
	})
	t.Run("completed by hand", func(t *testing.T) {
		r := failed(t)
		r.site.add(recoveryVideo+".f2.m4a", "by hand")
		if job := r.addAgain(); job.ID != "" || job.State != domain.JobSkipped {
			t.Errorf("job = %+v", job)
		}
	})
}

// recordingStore is the queue with a live job of which some parts are uploaded.
func recordingStore(t *testing.T, state domain.JobState, uploaded bool) ports.JobStore {
	t.Helper()
	store := openDispatchStore(t, time.Now)
	mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, Kind: domain.JobLive})
	job, _, err := store.Lease(t.Context(), "w", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if uploaded {
		segment := domain.LiveSegment{JobID: job.ID, Sequence: 1, Name: "aaaaaaaaaaa-000001.mkv", StartedAt: time.Now(), EndedAt: time.Now()}
		if err := errors.Join(store.SaveLiveSegment(t.Context(), segment),
			store.MarkLiveSegmentUploaded(t.Context(), job.ID, 1, time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	job.State, job.Identifier = state, "youtube-aaaaaaaaaaa"
	if err := store.Complete(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestSubmitNamesTheRecordingThatWasCutOff(t *testing.T) {
	parts, whole := originals("-000001.mkv"), originals("-000001.mkv", ".info.json")
	for name, tc := range map[string]struct {
		state    domain.JobState
		uploaded bool
		item     domain.ExistingItem
		again    bool // the existing job is named
		archived bool
	}{
		"failed":                 {domain.JobFailed, true, parts, true, false},
		"cancelled":              {domain.JobCancelled, true, parts, true, false},
		"failed at the very end": {domain.JobFailed, true, whole, false, true},
		"done":                   {domain.JobDone, true, whole, false, true},
		"another one's item":     {domain.JobFailed, false, whole, false, true},
		"another one's parts":    {domain.JobFailed, false, parts, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv()
			e.archive.existing[tc.item.Identifier] = tc.item
			// The store of the server, which also stops running jobs.
			store := (&RunningJobs{}).Store(recordingStore(t, tc.state, tc.uploaded))
			jobs, err := JobSubmitter{Store: store, Resolver: e.resolver, Archived: ArchivedVideos{Archive: e.archive, Items: e.items}}.
				Submit(t.Context(), []string{videoURL}, Options{Collection: "c"}, 0, 0)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("jobs = %+v, %v", jobs, err)
			}
			switch job := jobs[0]; {
			case tc.again && (!job.Existing || job.State != tc.state),
				tc.archived && (job.ID != "" || job.State != domain.JobSkipped),
				!tc.again && !tc.archived && (job.Existing || job.State != domain.JobQueued):
				t.Errorf("job = %+v", job)
			}
		})
	}
}

// A search over many videos knows no file names, so the item is looked at once more.
func TestCutOffVideosOfAChannel(t *testing.T) {
	e, archive := indexEnv(6)
	archive.hold(videoID(1), videoID(2))
	store := openDispatchStore(t, time.Now)
	for i := 1; i <= 2; i++ {
		id := videoID(i)
		mustDispatchEnqueue(t, store, domain.Job{URL: "https://www.youtube.com/watch?v=" + id})
		job, _, err := store.Lease(t.Context(), "w", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		job.State, job.Options.Fetch.Streams = domain.JobUploading, domain.StreamsSeparate
		job.Options.Upload = &domain.UploadJournal{Identifier: "youtube-" + id, Names: []string{id + ".f1.webm", id + ".f2.m4a"},
			Files: []domain.SentFile{{Name: id + ".f1.webm", Accepted: true}}}
		if err := store.Update(t.Context(), job); err != nil {
			t.Fatal(err)
		}
		job.State = domain.JobFailed
		if err := store.Complete(t.Context(), job); err != nil {
			t.Fatal(err)
		}
	}
	half, full := archive.existing["youtube-"+videoID(1)], archive.existing["youtube-"+videoID(2)]
	half.Files, full.Files = []string{videoID(1) + ".f1.webm"}, []string{videoID(2) + ".f1.webm", videoID(2) + ".f2.m4a"}
	archive.existing["youtube-"+videoID(1)], archive.existing["youtube-"+videoID(2)] = half, full
	jobs, err := JobSubmitter{Store: store, Resolver: e.resolver, Archived: ArchivedVideos{Archive: archive, Items: e.items}}.
		Submit(t.Context(), []string{channelURL}, Options{Collection: "c"}, 0, 0)
	if err != nil || len(jobs) != 6 {
		t.Fatalf("%d entries, %v", len(jobs), err)
	}
	for i, job := range jobs {
		want := domain.JobQueued
		switch {
		case strings.HasSuffix(job.URL, videoID(1)):
			want = domain.JobFailed
		case strings.HasSuffix(job.URL, videoID(2)):
			want = domain.JobSkipped
		}
		if job.State != want {
			t.Errorf("entry %d: %s is %s, want %s", i, job.URL, job.State, want)
		}
	}
}
