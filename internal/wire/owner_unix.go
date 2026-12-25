//go:build unix

package wire

import (
	"fmt"
	"os"
	"syscall"
)

func directoryOwner(path string) (owner, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return owner{}, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return owner{}, errNoOwner
	}
	return owner{user: int(stat.Uid), group: int(stat.Gid)}, nil
}

// becomeUser gives up the rights of root for good. The groups come first, while
// this is still allowed.
func becomeUser(who owner) error {
	if err := syscall.Setgroups([]int{who.group}); err != nil {
		return fmt.Errorf("leave the groups of root: %w", err)
	}
	if err := syscall.Setgid(who.group); err != nil {
		return fmt.Errorf("become group %d: %w", who.group, err)
	}
	if err := syscall.Setuid(who.user); err != nil {
		return fmt.Errorf("become user %d: %w", who.user, err)
	}
	return nil
}
