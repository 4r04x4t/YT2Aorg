package app

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// The page is read again for the download when the links of the first look do not
// work, or when that look is old. What it says then decides, also for the archive
// command: a publication cannot be taken back.
func TestDownloadedMetadataDecidesForTheArchiveCommand(t *testing.T) {
	closed := func(availability string) func(*domain.Info) {
		return func(info *domain.Info) { info.Availability = availability }
	}
	for name, tc := range map[string]struct {
		change func(*domain.Info)
		mode   domain.MembersMode // what an administrator has chosen for the channel
		status Status
		want   error
	}{
		"members only":            {change: closed("subscriber_only"), status: StatusSkipped, want: domain.ErrMembersOnly},
		"members only, kept":      {change: closed("subscriber_only"), mode: domain.MembersKeepPrivate, status: StatusSkipped, want: domain.ErrKeptPrivate},
		"members only, confirmed": {change: closed("subscriber_only"), mode: domain.MembersPublish, status: StatusDone},
		"private":                 {change: closed("private"), status: StatusSkipped, want: domain.ErrPrivateContent},
		"live again":              {change: func(info *domain.Info) { info.LiveStatus = "is_live" }, mode: domain.MembersPublish, status: StatusSkipped, want: ErrLiveNotFinished},
		"another video":           {change: func(info *domain.Info) { info.ID = "bbbbbbbbbbb" }, mode: domain.MembersPublish, status: StatusBlocked, want: domain.ErrAccessUnverified},
	} {
		t.Run(name, func(t *testing.T) {
			b := newAccessBench(t, "public", 0)
			if tc.mode != "" {
				b.choose(tc.mode)
			}
			e, info := b.env, b.resolver.infos[videoURL]
			tc.change(&info)
			e.downloader.infos[videoURL] = info
			report, err := b.runner.ArchiveMany(t.Context(), []string{videoURL}, Options{
				Collection: "c", Fetch: domain.FetchOptions{CookiesFile: "/session"},
			})
			if err != nil {
				t.Fatal(err)
			}
			result := report.Results[0]
			if result.Status != tc.status || !errors.Is(result.Err, tc.want) {
				t.Errorf("result = %s, %v; want %s, %v", result.Status, result.Err, tc.status, tc.want)
			}
			if uploaded := len(e.archive.uploaded) > 0; uploaded != (tc.want == nil) {
				t.Errorf("uploaded = %t", uploaded)
			}
		})
	}
}

// While the archive command downloads, the server may archive the same video.
func TestArchiveCommandLooksAgainBeforeItUploads(t *testing.T) {
	const infoFile, videoFile = recoveryVideo + ".info.json", recoveryVideo + ".webm"
	for name, tc := range map[string]struct {
		meanwhile map[string]string
		fill      bool
		status    Status
		want      error
	}{
		"finished":                 {meanwhile: map[string]string{infoFile: "{}", videoFile: "theirs"}, status: StatusSkipped, want: domain.ErrAlreadyArchived},
		"finished, to be filled":   {meanwhile: map[string]string{infoFile: "{}", videoFile: "theirs"}, fill: true, status: StatusSkipped, want: domain.ErrAlreadyArchived},
		"other container":          {meanwhile: map[string]string{infoFile: "{}", recoveryVideo + ".mp4": "theirs"}, status: StatusSkipped, want: domain.ErrAlreadyArchived},
		"in work":                  {meanwhile: map[string]string{infoFile: "{}"}, status: StatusBlocked, want: domain.ErrIncompleteItem},
		"unfinished, to be filled": {meanwhile: map[string]string{recoveryVideo + ".txt": "x"}, fill: true, status: StatusDone},
		"nothing":                  {status: StatusDone},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRecovery(t)
			w := r.worker()
			w.source.onDownload = func() {
				for file, content := range tc.meanwhile {
					r.site.add(file, content)
				}
			}
			report, err := w.archiver.ArchiveMany(t.Context(), []string{videoURL}, Options{Collection: "tests", FillIncomplete: tc.fill})
			if err != nil {
				t.Fatal(err)
			}
			result := report.Results[0]
			if result.Status != tc.status || !errors.Is(result.Err, tc.want) {
				t.Fatalf("result = %s, %v; want %s, %v", result.Status, result.Err, tc.status, tc.want)
			}
			if files := r.site.files(); tc.want != nil && !maps.Equal(files, tc.meanwhile) {
				t.Errorf("the item was changed: %v", slices.Sorted(maps.Keys(files)))
			}
		})
	}
}

type failingDownloader struct{ err error }

func (d failingDownloader) Download(context.Context, string, string, domain.FetchOptions) (ports.Download, error) {
	return ports.Download{}, d.err
}

// A job that has sent nothing yet has no part in an item that appears later.
func TestItemOfSomebodyElseAfterAFailedDownload(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		state domain.JobState
		kind  string
	}{
		"complete": {map[string]string{".info.json": "{}", ".mp4": "theirs"}, domain.JobSkipped, "already_archived"},
		"no video": {map[string]string{".info.json": "{}"}, domain.JobBlocked, "incomplete_item"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRecovery(t)
			fails := true
			r.adjust = func(w *worker) {
				if fails {
					w.archiver.Downloader = failingDownloader{errors.New("network is down")}
				}
				archiver := w.archiver
				w.RunnerFactory = func(_ context.Context, _ domain.Job, onEvent func(Event)) (ArchiveJobRunner, error) {
					archiver.OnEvent = onEvent
					return archiver, nil
				}
			}
			if job := r.runOnce(); job.State != domain.JobQueued || job.Identifier != recoveryItem {
				t.Fatalf("after the failed download: %s, item %q", job.State, job.Identifier)
			}
			fails = false
			for suffix, content := range tc.files {
				r.site.add(recoveryVideo+suffix, content)
			}
			if job := r.settle(); job.State != tc.state || job.ErrorKind != tc.kind {
				t.Errorf("job = %s, %s: %s", job.State, job.ErrorKind, job.ErrorMessage)
			}
			if files := r.site.files(); len(files) != len(tc.files) {
				t.Errorf("the item was changed: %v", slices.Sorted(maps.Keys(files)))
			}
		})
	}
}
