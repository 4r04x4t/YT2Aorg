//go:build unix

package ytdlp

import "os/exec"

// liveTree makes sure that everything a child process started ends with it.
// On Unix the process group does that.
type liveTree struct{}

// newLiveTree prepares cmd, which must come from exec.CommandContext and must
// not have been started.
func newLiveTree(cmd *exec.Cmd) *liveTree {
	setProcessGroup(cmd)
	return &liveTree{}
}

func (*liveTree) started() {}

func (*liveTree) release() {}
