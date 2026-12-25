//go:build journeys && linux

package journeys

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// commandLimit is how long a command may take before the journey fails.
const commandLimit = 4 * time.Minute

// output is what a program printed so far.
type output struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

// process is a yt2aorg command that was started.
type process struct {
	w     *world
	name  string
	cmd   *exec.Cmd
	out   *output
	ended chan struct{}
	err   error
}

// userEnvironment is the environment of the user's programs.
func (w *world) userEnvironment() []string {
	return []string{
		"HOME=" + w.home, "USER=" + userName, "LOGNAME=" + userName, "PATH=" + os.Getenv("PATH"),
		"LANG=en_US.UTF-8", "TMPDIR=" + w.dir,
	}
}

// start runs yt2aorg with args as an ordinary user. env adds to the
// environment of that user.
func (w *world) start(env []string, args ...string) *process {
	w.t.Helper()
	return w.startWith(func(*exec.Cmd) {}, env, args...)
}

// startWith is start with changes to the command before it runs.
func (w *world) startWith(change func(*exec.Cmd), env []string, args ...string) *process {
	w.t.Helper()
	cmd := exec.Command(filepath.Join(w.kit, "yt2aorg"), args...) // #nosec G204 -- the program under test
	cmd.Dir = w.home
	cmd.Env = append(w.userEnvironment(), env...)
	// The test is root of the sandbox. The program runs as an ordinary user
	// without any of root's rights.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 1000, HostID: 0, Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 1000, HostID: 0, Size: 1}},
	}
	if w.networkRight {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	return w.launchWith(change, fmt.Sprintf("yt2aorg %v", args), cmd)
}

// launch starts cmd and collects what it prints. It ends with the journey.
func (w *world) launch(name string, cmd *exec.Cmd) *process {
	w.t.Helper()
	return w.launchWith(func(*exec.Cmd) {}, name, cmd)
}

// launchWith is launch with changes to the command before it runs.
func (w *world) launchWith(change func(*exec.Cmd), name string, cmd *exec.Cmd) *process {
	w.t.Helper()
	p := &process{w: w, name: name, cmd: cmd, out: &output{}, ended: make(chan struct{})}
	p.cmd.Stdout, p.cmd.Stderr = p.out, p.out
	// Programs that a killed yt2aorg leaves behind hold its output open.
	p.cmd.WaitDelay = 2 * time.Second
	change(p.cmd)
	if err := p.cmd.Start(); err != nil {
		w.t.Fatalf("%s: %v", p.name, err)
	}
	go func() {
		p.err = p.cmd.Wait()
		close(p.ended)
	}()
	w.t.Cleanup(func() {
		_ = p.cmd.Process.Kill()
		<-p.ended
	})
	w.programs = append(w.programs, p)
	return p
}

// logPrograms shows what every command printed; of a repeated one the last.
func (w *world) logPrograms() {
	last := map[string]*process{}
	for _, p := range w.programs {
		last[p.name] = p
	}
	for _, p := range w.programs {
		if last[p.name] == p {
			w.t.Logf("%s printed:\n%s", p.name, p.out)
		}
	}
}

// wait returns the exit code; -1 means that a signal ended the program.
func (p *process) wait(limit time.Duration) int {
	p.w.t.Helper()
	select {
	case <-p.ended:
	case <-time.After(limit):
		p.w.t.Fatalf("%s still runs after %s:\n%s", p.name, limit, p.out)
	}
	if p.err != nil && !errors.Is(p.err, exec.ErrWaitDelay) && p.cmd.ProcessState == nil {
		p.w.t.Fatalf("%s: %v", p.name, p.err)
	}
	return p.cmd.ProcessState.ExitCode()
}

// signal sends sig to yt2aorg only, as a service manager or a crash would.
func (p *process) signal(sig syscall.Signal) {
	p.w.t.Helper()
	if err := p.cmd.Process.Signal(sig); err != nil {
		p.w.t.Fatalf("%s: send %s: %v", p.name, sig, err)
	}
}

// result is a finished command.
type result struct {
	code   int
	output string
}

// run runs yt2aorg with args to its end.
func (w *world) run(args ...string) result {
	w.t.Helper()
	return w.runWith(nil, args...)
}

func (w *world) runWith(env []string, args ...string) result {
	w.t.Helper()
	p := w.start(env, args...)
	code := p.wait(commandLimit)
	return result{code: code, output: p.out.String()}
}

// must runs yt2aorg and fails the journey unless it exits with code.
func (w *world) must(code int, args ...string) string {
	w.t.Helper()
	r := w.run(args...)
	if r.code != code {
		w.t.Fatalf("yt2aorg %v: exit code %d, want %d\n%s", args, r.code, code, r.output)
	}
	return r.output
}
