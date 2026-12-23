//go:build !unix && !windows

package ytdlp

import "os/exec"

type liveTree struct{}

func newLiveTree(*exec.Cmd) *liveTree { return &liveTree{} }

func (*liveTree) started() {}

func (*liveTree) release() {}
