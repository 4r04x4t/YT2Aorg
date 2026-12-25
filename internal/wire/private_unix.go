//go:build unix

package wire

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// privateDir creates dir with mode 0700 if needed and checks that it is a real
// directory (not a symlink) owned by the current user with no access for
// others. Shared locations such as /dev/shm need this check.
func privateDir(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || int(sys.Uid) != os.Getuid() {
		return fmt.Errorf("%s is not owned by this user", dir)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is accessible to other users", dir)
	}
	return nil
}

// ownerOnly reports whether a secret file belongs to this user, or to root, and is
// closed to everybody else.
func ownerOnly(info os.FileInfo) bool {
	owner, ok := info.Sys().(*syscall.Stat_t)
	return ok && (int(owner.Uid) == os.Getuid() || owner.Uid == 0) && info.Mode().Perm()&0o077 == 0
}
