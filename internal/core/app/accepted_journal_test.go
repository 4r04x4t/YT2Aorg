package app

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// namedDownload downloads the info.json and the other named files.
type namedDownload struct {
	ports.Downloader
	suffixes []string
	paths    map[string]string
}

func (d namedDownload) Download(_ context.Context, _, dir string, _ domain.FetchOptions) (ports.Download, error) {
	info := testInfo("aaaaaaaaaaa", videoURL)
	info.Availability = "public"
	out := ports.Download{Info: info}
	for _, suffix := range d.suffixes {
		name := "aaaaaaaaaaa" + suffix
		data := []byte("x" + suffix)
		if suffix == ".info.json" {
			data = info.Raw
		}
		d.paths[name] = filepath.Join(dir, name)
		if err := os.WriteFile(d.paths[name], data, 0o600); err != nil {
			return out, err
		}
		out.Files = append(out.Files, domain.File{Name: name, Path: d.paths[name], Size: int64(len(data))})
	}
	return out, nil
}

// The upload ends between the answer to one file and the announcement of the next:
// the next file cannot be read any more. What the archive accepted is in the journal
// by then, so no later run sends it again.
func TestAnAcceptedFileIsNotedBeforeTheNextOneIsRead(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		suffixes      []string
		first, broken string
		mode          domain.StreamMode
	}{
		"info.json":    {[]string{".info.json", ".webm"}, ".info.json", ".webm", ""},
		"video stream": {[]string{".info.json", ".f137.mp4", ".f140.m4a"}, ".f137.mp4", ".f140.m4a", domain.StreamsSeparate},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clock, f := newTestClock(), &probeIA{}
			e := newEnv()
			setInfo(e, func(info *domain.Info) { info.Availability = "public" })
			download := namedDownload{e.downloader, test.suffixes, map[string]string{}}
			first := "aaaaaaaaaaa" + test.first
			f.refuse = func(w http.ResponseWriter, sent string) bool {
				if sent != first {
					return false
				}
				if err := os.Truncate(download.paths["aaaaaaaaaaa"+test.broken], 0); err != nil {
					t.Error(err)
				}
				w.WriteHeader(http.StatusOK) // accepted, not listed yet
				return true
			}
			store := openDispatchStore(t, clock.now)
			archiver := e.archiver(t)
			archiver.OnEvent = nil
			archiver.Downloader = download
			archiver.Store = probeClient(t, f, iarchive.DefaultRetryPolicy())
			d := &Dispatcher{Store: store, Owner: "worker", Now: clock.now,
				RunnerFactory: func(context.Context, domain.Job, func(Event)) (ArchiveJobRunner, error) { return archiver, nil }}
			id := mustDispatchEnqueue(t, store, domain.Job{URL: videoURL,
				Options: domain.JobOptions{Fetch: domain.FetchOptions{Streams: test.mode}}}).ID

			_, _ = d.DispatchNext(t.Context())
			job := mustGetJob(t, store, id)
			accepted := false
			for _, file := range job.Options.Upload.Files {
				accepted = accepted || file.Name == first && file.Accepted
			}
			if !accepted || job.Options.Upload.Delivered() {
				t.Fatalf("journal = %+v, want %s accepted and the upload not delivered", job.Options.Upload.Files, first)
			}
			clock.advance(job.NotBefore.Sub(clock.now()) + time.Minute)
			mustDispatch(t, d)

			count := 0
			for _, put := range f.sent() {
				if filepath.Base(put) == first {
					count++
				}
			}
			if count != 1 {
				t.Errorf("%s was sent %d times: %v", first, count, f.sent())
			}
		})
	}
}
