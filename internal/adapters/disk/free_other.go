//go:build !linux && !darwin && !freebsd && !windows

package disk

import "errors"

// ErrUnsupported reports a platform without a free-space implementation.
var ErrUnsupported = errors.New("disk: free space is not supported on this platform")

func free(string) (uint64, error) {
	return 0, ErrUnsupported
}
