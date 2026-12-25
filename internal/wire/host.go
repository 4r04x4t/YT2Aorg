package wire

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"time"
)

// Host is what the web interface needs to know about the computer it runs on.
// Every field is replaceable in tests; nil selects the real one.
type Host struct {
	// Listen opens the listener of the web interface.
	Listen func(network, address string) (net.Listener, error)
	// LookPath finds a program, Executable is the running one.
	LookPath   func(string) (string, error)
	Executable func() (string, error)
	// UserID is the ID of this user, or -1 on Windows; UserName finds a name.
	UserID   func() int
	UserName func(id int) string
	// Owner returns who owns a directory. Become turns this process into that
	// user for good.
	Owner  func(path string) (owner, error)
	Become func(owner) error
	// ServiceDirs are the data directories that the installer uses.
	ServiceDirs []string
	// NewFolders are the folders that a program would find in its PATH that
	// starts now, on a system that tells running programs nothing.
	NewFolders func() []string
	// LookEvery is the pause between two looks for what is missing; 0 selects the
	// usual one.
	LookEvery time.Duration
}

// owner is the user and group of a directory.
type owner struct{ user, group int }

// errNoOwner reports a system without owners in the sense of Unix.
var errNoOwner = errors.New("this system does not tell the owner of a directory")

// host returns the functions of the real computer, except those that the system
// of a test replaces.
func (w *wiring) host() Host {
	host := w.sys.Host
	if host.Listen == nil {
		host.Listen = net.Listen
	}
	if host.LookPath == nil {
		host.LookPath = exec.LookPath
	}
	if host.Executable == nil {
		host.Executable = os.Executable
	}
	if host.UserID == nil {
		host.UserID = os.Getuid
	}
	if host.UserName == nil {
		host.UserName = userName
	}
	if host.Owner == nil {
		host.Owner = directoryOwner
	}
	if host.Become == nil {
		host.Become = becomeUser
	}
	if host.NewFolders == nil {
		host.NewFolders = registeredFolders
	}
	if host.ServiceDirs == nil {
		host.ServiceDirs = []string{"/var/lib/yt2aorg", "/var/db/yt2aorg"}
	}
	return host
}

func userName(id int) string {
	found, err := user.LookupId(strconv.Itoa(id))
	if err != nil {
		return ""
	}
	return found.Username
}

// samePath reports whether two names lead to the same program.
func samePath(a, b string) bool {
	realA, errA := filepath.EvalSymlinks(a)
	realB, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && realA == realB
}
