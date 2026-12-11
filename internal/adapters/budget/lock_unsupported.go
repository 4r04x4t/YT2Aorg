//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !windows

package budget

import (
	"errors"
	"os"
)

func tryLockUsage(*os.File) (bool, error) {
	return false, errors.New("data cap file locking is unsupported on this platform")
}

func unlockUsage(*os.File) error {
	return nil
}
