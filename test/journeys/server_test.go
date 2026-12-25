//go:build journeys && linux

package journeys

import (
	"fmt"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// quickServer are settings that a user may choose too. They only shorten the
// waiting: the defaults would make the journeys take many minutes.
func quickServer() []string {
	return []string{
		"collection: " + collection,
		"rate_limit: {sleep_requests: 0s, sleep_min: 0s, sleep_max: 0s}",
		"server: {lease: 6s, heartbeat: 1s, poll: 200ms, backoff_base: 1s, backoff_max: 2s}",
	}
}

// startServer runs `yt2aorg serve` and waits until it is ready.
func (w *world) startServer(env ...string) *process {
	w.t.Helper()
	server := w.start(env, "serve")
	w.eventually(time.Minute, "server start", func() error { return contains(server.out.String(), "server ready") })
	return server
}

// stop ends the server like a service manager and expects a clean exit.
func (p *process) stop() {
	p.w.t.Helper()
	p.signal(syscall.SIGTERM)
	if code := p.wait(30 * time.Second); code != 0 {
		p.w.t.Errorf("%s ended with exit code %d after SIGTERM:\n%s", p.name, code, p.out)
	}
}

var jobLine = regexp.MustCompile(`(?m)^([0-9a-zA-Z-]{8,})\t(\w+)\t(\d+)\t`)

// job is a line of `yt2aorg jobs list`.
type job struct{ id, state, attempts string }

func (w *world) jobs() []job {
	w.t.Helper()
	var jobs []job
	for _, match := range jobLine.FindAllStringSubmatch(w.must(0, "jobs", "list"), -1) {
		jobs = append(jobs, job{id: match[1], state: match[2], attempts: match[3]})
	}
	return jobs
}

// waitForJob waits until the only job is in one of the states.
func (w *world) waitForJob(limit time.Duration, states ...string) job {
	w.t.Helper()
	var last job
	w.eventually(limit, "job "+strings.Join(states, " or "), func() error {
		jobs := w.jobs()
		if len(jobs) != 1 {
			return fmt.Errorf("jobs: %+v", jobs)
		}
		last = jobs[0]
		for _, state := range states {
			if last.state == state {
				return nil
			}
		}
		return fmt.Errorf("job: %+v", last)
	})
	return last
}

// TestServerWithoutTelegram uses the server from the command line only.
func TestServerWithoutTelegram(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const id, second = "queueVideo1", "queueVideo2"
		w.site.publish(video{id: id, title: "Queued"}, video{id: second, title: "Queued for two"})
		// Without the web interface nobody could finish the setup of a running server.
		w.writeConfig(append(quickServer(), "web: {enabled: false}")...)
		refused := w.must(1, "serve")
		w.expect("a server without keys", refused, "yt2aorg setup", "Internet Archive keys")

		w.saveKeys(secretKey)
		server := w.startServer()
		w.expect("the first lines of the server", server.out.String(), "Telegram bot: off", "yt2aorg jobs add <link>",
			"yt2aorg channels add <link>")
		w.expect("jobs add", w.must(0, "jobs", "add", watchURL(id)), "Queued 1 job(s).")
		done := w.waitForJob(time.Minute, "done")
		w.expect("jobs show", w.must(0, "jobs", "show", done.id), "State: done", "https://archive.org/details/youtube-"+id)
		checkItem(w, "youtube-"+id, id)

		// A service runs and the user starts another server by hand. Both work
		// on the same queue, and each video is archived once.
		other := w.startServer()
		w.must(0, "jobs", "add", watchURL(second))
		w.waitForUpload(second)
		other.stop()

		downloads := w.site.count("GET media")
		w.expect("the same link again", w.must(0, "jobs", "add", watchURL(id)), "Queued 0 job(s).", "Already on archive.org",
			"https://archive.org/details/youtube-"+id)
		server.stop()
		if left := w.leftovers(); len(left) > 0 {
			t.Errorf("files stay on the disk: %v", left)
		}

		before := w.must(0, "jobs", "list")
		again := w.startServer()
		time.Sleep(3 * time.Second)
		if after := w.must(0, "jobs", "list"); after != before {
			t.Errorf("a restart changed finished jobs:\n%s\n%s", before, after)
		}
		again.stop()
		if w.site.count("GET media") != downloads {
			t.Error("a video that is on archive.org was downloaded again")
		}
	})
}

// waitForUpload waits until a video is archived and all jobs are finished.
func (w *world) waitForUpload(id string) {
	w.t.Helper()
	w.eventually(2*time.Minute, "a second finished job", func() error {
		if finished := strings.Count(w.must(0, "jobs", "list"), "\tdone\t"); finished != 2 {
			return fmt.Errorf("%d jobs are done", finished)
		}
		return nil
	})
	checkItem(w, "youtube-"+id, id)
	if uploads := w.archive.count(id + ".mp4 -> 200"); uploads != 1 {
		w.t.Errorf("%s was uploaded %d times", id, uploads)
	}
}

// TestServerWaitsForItsKeys starts a server that nobody has set up. It takes links, and
// goes on by itself when the keys are stored in a terminal.
func TestServerWaitsForItsKeys(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		const id = "queueVideo1"
		w.site.publish(video{id: id, title: "Queued before the setup"})
		w.writeConfig(quickServer()...)
		server := w.start(nil, "serve")
		w.eventually(time.Minute, "server start", func() error {
			return contains(server.out.String(), "server waits for its setup")
		})
		w.expect("the first lines of the server", server.out.String(), "Internet Archive keys", "Web interface: http://127.0.0.1:8091",
			"yt2aorg web login")
		w.expect("web login", w.must(0, "web", "login"), "http://127.0.0.1:8091/login#t=")
		w.expect("jobs add", w.must(0, "jobs", "add", watchURL(id)), "Queued 1 job(s).")
		time.Sleep(2 * time.Second)
		if waiting := w.waitForJob(time.Minute, "queued"); waiting.attempts != "0" {
			t.Errorf("a job ran without keys: %+v", waiting)
		}

		w.saveKeys(secretKey)
		done := w.waitForJob(2*time.Minute, "done")
		w.expect("jobs show", w.must(0, "jobs", "show", done.id), "State: done", "https://archive.org/details/youtube-"+id)
		checkItem(w, "youtube-"+id, id)
		server.stop()
	})
}
