//go:build !unix

package ytdlp

import "os"

// interrupt ends yt-dlp: outside Unix, no signal asks a process without a
// console to finish.
func interrupt(process *os.Process) error { return process.Kill() }
