package disk

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
)

// ErrEmptyPath reports that Free was called without a directory.
var ErrEmptyPath = errors.New("disk: empty directory path")

// Space implements ports.DiskSpace for the local file systems.
type Space struct{}

// Free returns the bytes available to an unprivileged user on the file system
// that holds dir.
func (Space) Free(dir string) (uint64, error) {
	return Free(dir)
}

// Free returns the bytes available to an unprivileged user on the file system
// that holds dir. The error wraps os.ErrNotExist when dir does not exist.
func Free(dir string) (uint64, error) {
	if dir == "" {
		return 0, ErrEmptyPath
	}
	n, err := free(dir)
	if err != nil {
		return 0, fmt.Errorf("disk: free space of %q: %w", dir, err)
	}
	return n, nil
}

// integer lists the field types statfs uses for block counts and sizes on
// the supported platforms.
type integer interface {
	~int32 | ~int64 | ~uint32 | ~uint64
}

// nonNegative converts a block count or size to uint64, mapping negative
// values (FreeBSD reports negative availability when the reserve is in use)
// to zero.
func nonNegative[T integer](v T) uint64 {
	if v < 0 {
		return 0
	}
	return uint64(v)
}

// mulSaturating multiplies blocks by size and saturates at math.MaxUint64.
func mulSaturating(blocks, size uint64) uint64 {
	hi, lo := bits.Mul64(blocks, size)
	if hi != 0 {
		return math.MaxUint64
	}
	return lo
}
