//go:build unix

package ytdlp

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// pipeInput is a pipe that ffmpeg inherits. Nobody else can see or open it.
type pipeInput struct{ r, w *os.File }

// newSecondInput returns the input for the second separate format.
func newSecondInput() (liveInput, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create ffmpeg input: %w", err)
	}
	return &pipeInput{r: r, w: w}, nil
}

// The first of a command's ExtraFiles is descriptor 3, after the three
// standard streams.
func (*pipeInput) args() []string { return []string{"-i", "pipe:3"} }

func (i *pipeInput) attach(cmd *exec.Cmd) error {
	cmd.ExtraFiles = []*os.File{i.r}
	return nil
}

func (i *pipeInput) started() { _ = i.r.Close() }

func (i *pipeInput) writer(context.Context) (io.Writer, error) { return i.w, nil }

// Close implements liveInput.
func (i *pipeInput) Close() error {
	_ = i.r.Close() // already closed once ffmpeg runs
	return i.w.Close()
}
