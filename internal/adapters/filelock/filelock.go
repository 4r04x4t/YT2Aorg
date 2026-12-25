// Package filelock takes advisory locks on open files, on every system that
// YT2Aorg runs on. A lock belongs to the open file: the system releases it when
// the file is closed or the process ends, however it ends. So a lock that can be
// taken proves that its last owner is gone.
package filelock

import "errors"

// ErrUnsupported reports a system without file locks.
var ErrUnsupported = errors.New("file locks are not supported on this system")
