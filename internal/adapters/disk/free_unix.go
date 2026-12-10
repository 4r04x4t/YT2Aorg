//go:build linux || darwin || freebsd

package disk

import "golang.org/x/sys/unix"

// free returns the space available to unprivileged users (f_bavail).
func free(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return mulSaturating(nonNegative(st.Bavail), nonNegative(st.Bsize)), nil
}
