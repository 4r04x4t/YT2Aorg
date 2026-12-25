//go:build !unix

package wire

import (
	"errors"
	"fmt"
	"os"
)

// privateDir creates dir if needed and checks that it is a directory. On
// systems without Unix ownership the user's own RAM-disk path is trusted.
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
	return nil
}

// ownerOnly cannot tell who may read a file here.
func ownerOnly(os.FileInfo) bool { return true }
