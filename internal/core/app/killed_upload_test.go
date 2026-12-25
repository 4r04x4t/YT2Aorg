package app

import (
	"errors"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// heldUpload is an upload that archive.org reads and does not answer.
type heldUpload struct {
	suffix string
	// half stops reading in the middle. keep stores a file that arrived whole.
	half, keep bool
	arrived    chan struct{}
	// sum is the checksum of the file.
	sum string
	// gone is closed when the program is dead.
	gone chan struct{}
}

// hold makes the site hold the first upload of a file with this suffix.
func (s *archiveSite) hold(held *heldUpload) {
	held.arrived, held.gone = make(chan struct{}), make(chan struct{})
	taken := false
	s.configure(func(s *archiveSite) {
		s.onPut = func(_ http.ResponseWriter, r *http.Request, item, name string) bool {
			s.mu.Lock()
			mine := !taken && strings.HasSuffix(name, held.suffix)
			taken = taken || mine
			s.mu.Unlock()
			if !mine {
				return false
			}
			size := r.ContentLength
			if held.half {
				size /= 2
			}
			body, err := io.ReadAll(io.LimitReader(r.Body, size))
			if err == nil && held.keep {
				s.store(item, name, r.Header, body)
			}
			held.sum = r.Header.Get("Content-MD5")
			close(held.arrived)
			<-held.gone
			panic(http.ErrAbortHandler)
		}
	})
}

// killDuring runs command and ends it with SIGKILL while the site holds the upload.
func killDuring(t *testing.T, command *exec.Cmd, output interface{ String() string }, held *heldUpload) {
	t.Helper()
	defer close(held.gone)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- command.Wait() }()
	select {
	case <-held.arrived:
	case err := <-ended:
		t.Fatalf("the program ended before the upload: %v\n%s", err, output)
	case <-time.After(time.Minute):
		_ = command.Process.Kill()
		t.Fatalf("no upload began\n%s", output)
	}
	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := <-ended; !errors.As(err, &exit) || exit.ExitCode() != -1 {
		t.Fatalf("the program was not killed: %v\n%s", err, output)
	}
}

// killDuringUpload lets a server process upload until the site holds a file, and
// kills it.
func (r *recovery) killDuringUpload(held *heldUpload) {
	r.t.Helper()
	r.site.hold(held)
	command, output := childProcess(r.t, "TestRecoveryWorker", recoveryWorkerEnv, r.cfg)
	killDuring(r.t, command, output, held)
}

// countAgain counts from now on how often the held file is sent once more. A new
// attempt has an info.json of its own, which is another file.
func countAgain(site *archiveSite, held *heldUpload) func() int {
	var times int
	site.configure(func(s *archiveSite) {
		s.onPut = func(_ http.ResponseWriter, r *http.Request, _, name string) bool {
			if strings.HasSuffix(name, held.suffix) && r.Header.Get("Content-MD5") == held.sum {
				s.configure(func(*archiveSite) { times++ })
			}
			return false
		}
	})
	return func() int {
		site.mu.Lock()
		defer site.mu.Unlock()
		return times
	}
}

// The server is killed when archive.org has the whole file and has not answered yet.
// Nobody knows then whether it took the file, so no later run sends it by itself: it
// waits for the listing, and then for its owner.
func TestKilledAfterTheWholeFileWasSent(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{".info.json", ".description", ".webm"} {
		t.Run(suffix+" is listed later", func(t *testing.T) {
			t.Parallel()
			r := newRecovery(t)
			r.site.configure(func(s *archiveSite) { s.lag, s.mediaLag = 3*time.Hour, 3*time.Hour })
			held := &heldUpload{suffix: suffix, keep: true}
			r.killDuringUpload(held)
			again := countAgain(r.site, held)
			job := r.settle()
			if job.State != domain.JobDone || again() != 0 {
				t.Fatalf("job = %s %q %q, sent %d times again, want done and never", job.State, job.ErrorKind, job.ErrorMessage, again())
			}
		})
		t.Run(suffix+" is never listed", func(t *testing.T) {
			t.Parallel()
			r := newRecovery(t)
			held := &heldUpload{suffix: suffix}
			r.killDuringUpload(held)
			again := countAgain(r.site, held)
			job := r.settle()
			requireKind(t, job, domain.JobBlocked, UploadUnlistedKind)
			if waited := r.cfg.Clock.Sub(recoveryStart); again() != 0 || waited < listingGrace {
				t.Fatalf("sent %d times again after %s, want never within a day", again(), waited)
			}
			r.retry(job)
			r.requireArchived(r.settle())
		})
	}
}

// Before the whole file is there, archive.org stores nothing. The next run sends it
// without waiting for anybody.
func TestKilledInTheMiddleOfAFile(t *testing.T) {
	t.Parallel()
	r := newRecovery(t)
	r.cfg.Padding = 64 << 20
	r.killDuringUpload(&heldUpload{suffix: ".webm", half: true})
	r.site.configure(func(s *archiveSite) { s.onPut = nil })
	r.cfg.Padding = 0
	r.requireArchived(r.settle())
	if waited := r.cfg.Clock.Sub(recoveryStart); waited > time.Hour {
		t.Errorf("waited %s", waited)
	}
}

// The connection breaks after the whole file, and the server goes on running. That
// uses up no attempt, sends nothing again and needs nobody when the file turns up.
func TestLostAnswerIsNoFailure(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{".info.json", ".description", ".webm"} {
		t.Run(suffix, func(t *testing.T) {
			t.Parallel()
			r := newRecovery(t)
			r.cfg.Attempts = 1
			lost := false
			r.site.configure(func(s *archiveSite) {
				s.lag = 2 * time.Hour
				s.afterPut = func(_, name string) {
					if strings.HasSuffix(name, suffix) && !lost {
						lost = true
						panic(http.ErrAbortHandler)
					}
				}
			})
			requireKind(t, r.runOnce(), domain.JobQueued, uploadPendingKind)
			r.requireArchived(r.settle())
			sent := 0
			for _, put := range r.site.uploads() {
				if strings.HasSuffix(put, suffix) {
					sent++
				}
			}
			// A new attempt has an info.json of its own, which replaces the first one.
			if want := map[bool]int{true: 2, false: 1}[suffix == ".info.json"]; !lost || sent != want {
				t.Errorf("sent %d times, want %d: %v", sent, want, r.site.uploads())
			}
		})
	}
}
