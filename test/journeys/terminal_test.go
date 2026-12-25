//go:build journeys && linux

package journeys

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// terminal is a window in which a program runs.
type terminal struct {
	keyboard *os.File // what the user types, and what the screen shows
	line     *os.File // what the program uses
}

// openTerminal makes a terminal that exists only in the sandbox.
func (w *world) openTerminal() *terminal {
	w.t.Helper()
	dir := filepath.Join(w.dir, "pts")
	err := os.Mkdir(dir, 0o700)
	if err == nil {
		err = unix.Mount("devpts", dir, "devpts", unix.MS_NOSUID|unix.MS_NOEXEC, "newinstance,ptmxmode=0600,mode=0600")
	}
	if err != nil {
		w.t.Fatalf("make a terminal: %v", err)
	}
	term := &terminal{}
	if term.keyboard, err = os.OpenFile(filepath.Join(dir, "ptmx"), os.O_RDWR|unix.O_NOCTTY, 0); err != nil { // #nosec G304 -- in the directory of the test
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = term.keyboard.Close() })
	number, err := unix.IoctlGetInt(int(term.keyboard.Fd()), unix.TIOCGPTN) // #nosec G115 -- a small number
	if err == nil {
		err = unix.IoctlSetPointerInt(int(term.keyboard.Fd()), unix.TIOCSPTLCK, 0) // #nosec G115 -- a small number
	}
	if err != nil {
		w.t.Fatalf("unlock the terminal: %v", err)
	}
	if term.line, err = os.OpenFile(filepath.Join(dir, strconv.Itoa(number)), os.O_RDWR|unix.O_NOCTTY, 0); err != nil { // #nosec G304 -- in the directory of the test
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = term.line.Close() })
	return term
}

// echoes reports whether the terminal shows what is typed.
func (term *terminal) echoes(t *testing.T) bool {
	t.Helper()
	state, err := unix.IoctlGetTermios(int(term.line.Fd()), unix.TCGETS) // #nosec G115 -- a small number
	if err != nil {
		t.Fatal(err)
	}
	return state.Lflag&unix.ECHO != 0
}

func (term *terminal) press(t *testing.T, keys string) {
	t.Helper()
	if _, err := io.WriteString(term.keyboard, keys); err != nil {
		t.Fatal(err)
	}
}

// startInTerminal runs yt2aorg in the foreground of a terminal. The program's
// output is the screen.
func (w *world) startInTerminal(term *terminal, args ...string) *process {
	w.t.Helper()
	var screen io.Writer
	p := w.startWith(func(cmd *exec.Cmd) {
		screen = cmd.Stdout
		cmd.Stdin, cmd.Stdout, cmd.Stderr = term.line, term.line, term.line
		cmd.SysProcAttr.Setsid, cmd.SysProcAttr.Setctty = true, true
	}, nil, args...)
	go func() { _, _ = io.Copy(screen, term.keyboard) }() // ends when the terminal is closed
	return p
}

// TestSetupStoppedAtTheSecretKey stops when asked for the secret
// key, which is hidden while it is typed. Ctrl+C must end the program at once,
// store nothing, and leave a terminal that shows again what is typed.
func TestSetupStoppedAtTheSecretKey(t *testing.T) {
	journey(t, 3*time.Minute, func(w *world) {
		const ctrlC = "\x03"
		term := w.openTerminal()
		program := w.startInTerminal(term, "setup", "--skip-tools")
		w.eventually(time.Minute, "the question for the access key", func() error {
			return contains(program.out.String(), "Access key: ")
		})
		term.press(t, accessKey+"\n")
		w.eventually(time.Minute, "the question for the secret key", func() error {
			return contains(program.out.String(), "Secret key (not shown): ")
		})
		w.eventually(10*time.Second, "a hidden answer", func() error {
			if term.echoes(t) {
				return errors.New("the terminal shows what is typed")
			}
			return nil
		})
		term.press(t, "half-a-secret"+ctrlC)
		if code := program.wait(10 * time.Second); code != 1 {
			t.Errorf("exit code %d after Ctrl+C", code)
		}
		w.eventually(5*time.Second, "the last words", func() error { return contains(program.out.String(), "Stopped.") })
		t.Logf("the screen:\n%s", program.out)
		for _, wrong := range []string{"context canceled", "half-a-secret"} {
			if contains(program.out.String(), wrong) == nil {
				t.Errorf("the screen shows %q", wrong)
			}
		}
		if !term.echoes(t) {
			t.Error("the terminal still hides what is typed")
		}
		if _, err := os.Stat(filepath.Join(w.home, ".config", "internetarchive", "ia.ini")); !os.IsNotExist(err) {
			t.Errorf("keys were stored: %v", err)
		}
	})
}
