//go:build !unix

package ytdlp

import "os/exec"

// setProcessGroup is best effort outside Unix: context cancellation kills the
// yt-dlp process itself (exec.CommandContext's default), and Cmd.WaitDelay
// stops waiting for helpers that keep its output open.
func setProcessGroup(*exec.Cmd) {}
