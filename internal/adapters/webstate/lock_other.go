//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !windows

package webstate

import (
	"errors"
	"io/fs"
	"os"
)

var errNoLock = errors.New("file locks are not supported on this system")

func lockFile(*os.File, bool) (bool, error) { return false, errNoLock }

func unlockFile(*os.File) error { return nil }

func ownedByMe(fs.FileInfo) bool { return true }
