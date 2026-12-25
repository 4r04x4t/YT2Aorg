package app

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// recovery is one queued video, the archive it goes to, and the server
// processes that work on it one after the other.
type recovery struct {
	t    *testing.T
	site *archiveSite
	job  domain.Job
	cfg  workerConfig
	// downloads and requests count the downloads and all requests to the video's
	// site in the runs of this process.
	downloads, requests int64
	// gone, when set, is what the site says about the video.
	gone error
	// adjust, when set, changes every server before its first job.
	adjust func(*worker)
}

func newRecovery(t *testing.T) *recovery {
	t.Helper()
	site := newArchiveSite(t)
	dir := t.TempDir()
	r := &recovery{t: t, site: site, cfg: workerConfig{
		Site: site.server.URL, Cert: site.certificate(), DB: filepath.Join(dir, "jobs.sqlite"),
		Work: filepath.Join(dir, "work"), Clock: recoveryStart, Media: ".webm", Image: ".webp",
	}}
	store := r.openStore()
	r.job = mustDispatchEnqueue(t, store, domain.Job{URL: videoURL, Options: domain.JobOptions{Collection: "tests"}})
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *recovery) openStore() *sqlstore.Store {
	r.t.Helper()
	store, err := sqlstore.Open(r.t.Context(), r.cfg.DB, sqlstore.WithNow(func() time.Time { return r.cfg.Clock }), sqlstore.WithoutFlush())
	if err != nil {
		r.t.Fatal(err)
	}
	return store
}

func (r *recovery) stored() domain.Job {
	r.t.Helper()
	store := r.openStore()
	defer func() { _ = store.Close() }()
	job, err := store.Get(r.t.Context(), r.job.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	return job
}

// worker starts a server in this process.
func (r *recovery) worker() *worker {
	r.t.Helper()
	w, err := newWorker(r.cfg, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = w.store.Close() })
	if r.adjust != nil {
		r.adjust(w)
	}
	return w
}

// runOnce lets a new server process run the job once.
func (r *recovery) runOnce() domain.Job {
	r.t.Helper()
	r.site.setClock(r.cfg.Clock)
	w := r.worker()
	w.source.gone = r.gone
	handled, err := w.DispatchNext(r.t.Context())
	if err != nil || !handled {
		r.t.Fatalf("dispatch: handled=%t err=%v job=%+v", handled, err, r.stored())
	}
	r.downloads += w.source.downloads.Load()
	r.requests += w.source.requests.Load()
	if err := w.store.Close(); err != nil {
		r.t.Fatal(err)
	}
	return r.stored()
}

// wait moves the clock to the moment when the job can run again.
func (r *recovery) wait(job domain.Job) {
	due := job.NotBefore
	if job.State != domain.JobQueued {
		due = job.LeaseExpires
	}
	if due.After(r.cfg.Clock) {
		r.cfg.Clock = due
	}
	r.cfg.Clock = r.cfg.Clock.Add(time.Second)
}

// settle restarts the server until the job has ended, and returns it.
func (r *recovery) settle() domain.Job {
	r.t.Helper()
	job := r.stored()
	for range 60 {
		switch job.State {
		case domain.JobDone, domain.JobFailed, domain.JobSkipped, domain.JobBlocked, domain.JobCancelled:
			return job
		}
		r.wait(job)
		job = r.runOnce()
	}
	r.t.Fatalf("the job does not end: %+v", job)
	return job
}

// requireArchived fails unless the job is done and its item, the only one, holds
// one complete set of files.
func (r *recovery) requireArchived(job domain.Job) {
	r.t.Helper()
	files := r.site.files()
	if job.State != domain.JobDone || job.ItemURL != "https://archive.org/details/"+recoveryItem || job.ErrorKind != "" {
		r.t.Fatalf("job = %s %q %q at %q\nitem holds %v",
			job.State, job.ErrorKind, job.ErrorMessage, job.ItemURL, slices.Sorted(maps.Keys(files)))
	}
	if ids := r.site.identifiers(); !slices.Equal(ids, []string{recoveryItem}) {
		r.t.Fatalf("items = %v", ids)
	}
	r.requireOneSet(files)
}

// requireOneSet checks for one description, one thumbnail, one info.json, and
// the media that this info.json describes.
func (r *recovery) requireOneSet(files map[string]string) {
	r.t.Helper()
	names := slices.Sorted(maps.Keys(files))
	var info struct {
		Attempt string `json:"attempt"`
	}
	if err := json.Unmarshal([]byte(files[recoveryVideo+".info.json"]), &info); err != nil {
		r.t.Fatalf("info.json: %v; item holds %v", err, names)
	}
	want := map[string]int{"thumbnail": 1, "the same for everybody": 1, files[recoveryVideo+".info.json"]: 1}
	if r.cfg.Separate {
		// The two streams may come from two attempts, so only their number counts.
		want["media"] = 2
	} else {
		want["video "+info.Attempt] = 1
	}
	got := map[string]int{}
	for name, content := range files {
		if r.cfg.Separate && domain.IsMediaFile(name) {
			content = "media"
		}
		got[content]++
	}
	if !maps.Equal(got, want) {
		r.t.Errorf("item holds %v with %v, want %v", names, got, want)
	}
}

// unansweredFile names the file whose last bytes the job was about to send, or "".
func unansweredFile(job domain.Job) string {
	if job.Options.Upload != nil {
		for _, file := range job.Options.Upload.Files {
			if file.Unanswered {
				return file.Name
			}
		}
	}
	return ""
}

// requireFinished settles the job of a server that was cut off. The item becomes
// complete without anybody's help, except when that server had just noted that it
// sends the last bytes of a file and did not send them. From the note alone nobody can
// tell that from an answer that was lost, so the job waits for the file and then for
// its owner, instead of risking to send a file twice. asked reports that case.
func (r *recovery) requireFinished() (asked bool) {
	r.t.Helper()
	unanswered := unansweredFile(r.stored())
	job := r.settle()
	if unanswered == "" || slices.Contains(r.site.uploads(), recoveryItem+"/"+unanswered) {
		r.requireArchived(job)
		return false
	}
	r.release(job)
	r.requireArchived(r.settle())
	return true
}

// TestKilledServerFinishesTheUpload kills the server with SIGKILL at every
// step of a run: before and after each write to the job store, each request to
// the archive and the download. The next server must finish the same item, see
// requireFinished.
func TestKilledServerFinishesTheUpload(t *testing.T) {
	t.Parallel()
	variants := map[string]func(*recovery){
		"same files": func(*recovery) {},
		// The site delivers another container and thumbnail after the restart.
		"other names": func(r *recovery) { r.cfg.Media, r.cfg.Image = ".mp4", ".jpg" },
		// The archive needs ten minutes to list a file, and as long again for its
		// checksum.
		"slow archive, other names": func(r *recovery) {
			r.site.configure(func(s *archiveSite) { s.lag, s.sumLag = 10*time.Minute, 10*time.Minute })
			r.cfg.Media, r.cfg.Image = ".mp4", ".jpg"
		},
	}
	total, killed := runUntilKilled(t, newRecovery(t).cfg)
	if killed || total < 30 {
		t.Fatalf("undisturbed run: %d steps, killed=%t", total, killed)
	}
	for name, change := range variants {
		for at := int64(1); at <= total; at++ {
			t.Run(fmt.Sprintf("%s/step %d", name, at), func(t *testing.T) {
				t.Parallel()
				r := newRecovery(t)
				if strings.HasPrefix(name, "slow") {
					change(r)
					r.cfg.Media, r.cfg.Image = ".webm", ".webp"
				}
				r.cfg.KillAt = at
				if _, killed := runUntilKilled(t, r.cfg); !killed && !strings.HasPrefix(name, "slow") {
					t.Fatal("the server was not killed")
				}
				r.cfg.KillAt = 0
				change(r)
				r.requireFinished()
			})
		}
	}
}
