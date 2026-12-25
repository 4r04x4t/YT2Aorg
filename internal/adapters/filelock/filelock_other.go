//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !windows

package filelock

import "os"

// TryLock always fails with ErrUnsupported.
func TryLock(*os.File) (locked bool, err error) { return false, ErrUnsupported }

// Unlock does nothing.
func Unlock(*os.File) error { return nil }
