//go:build unix

package ytdlp

import (
	"os"
	"syscall"
)

// interrupt asks yt-dlp to finish, as Ctrl+C does. Only yt-dlp itself gets the
// signal: its single-file builds pass it on to the process they start, and a
// second one would end that while it writes.
func interrupt(process *os.Process) error { return process.Signal(syscall.SIGINT) }
