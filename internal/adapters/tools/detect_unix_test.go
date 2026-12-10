//go:build linux || darwin || freebsd

package tools

import (
	"errors"
	"syscall"
	"testing"
	"time"
)

func TestDetectKillsTheToolsProcessGroup(t *testing.T) {
	pid, _ := detectHanging(t)
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d still running after Detect returned (kill -0: %v)", pid, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
