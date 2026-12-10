//go:build !linux && !darwin && !freebsd

package tools

import "os/exec"

// killProcessGroupOnCancel keeps the default cancellation, which kills only
// the tool's own process; cmd.WaitDelay still bounds the wait for output.
func killProcessGroupOnCancel(*exec.Cmd) {}
