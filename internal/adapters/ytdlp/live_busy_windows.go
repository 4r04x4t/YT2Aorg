package ytdlp

import (
	"errors"

	"golang.org/x/sys/windows"
)

// fileBusy reports whether another program has the file open in a way that
// forbids the operation. Replacing a file that is open gives "access denied".
func fileBusy(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
