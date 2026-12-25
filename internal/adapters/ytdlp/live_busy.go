package ytdlp

import (
	"os"
	"time"
)

// busyFor is how long a file operation waits for another program to let go of a
// file. A virus scanner or a rename that is just ending needs far less.
const busyFor = 5 * time.Second

// whenFree runs a file operation again while another program holds the file.
// Only Windows refuses such an operation; elsewhere it runs once.
func whenFree(operation func() error) error { return whileBusy(operation, fileBusy, busyFor) }

func whileBusy(operation func() error, busy func(error) bool, limit time.Duration) error {
	began := time.Now()
	for pause := time.Millisecond; ; pause = min(2*pause, 100*time.Millisecond) {
		err := operation()
		if err == nil || !busy(err) || time.Since(began) > limit {
			return err
		}
		time.Sleep(pause)
	}
}

// moveFile is os.Rename for files that another program may still look at.
func moveFile(from, to string) error {
	return whenFree(func() error { return os.Rename(from, to) })
}
