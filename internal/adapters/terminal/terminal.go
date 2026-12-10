// Package terminal implements cli.Prompt: it reads answers from standard
// input and, when that is a terminal, reads secrets without echoing them.
package terminal

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/term"
)

// ErrNoInput reports that input ended before an answer was given.
var ErrNoInput = errors.New("no input (run with --non-interactive in scripts)")

// Prompt asks questions on out and reads answers from in.
type Prompt struct {
	in           *bufio.Reader
	out          io.Writer
	fd           int
	isTerminal   func(fd int) bool
	readPassword func(fd int) ([]byte, error)
}

// New returns a Prompt. fd is the file descriptor of in, used to hide secret
// input when it is a terminal; pass -1 when in is not a file.
func New(in io.Reader, out io.Writer, fd int) *Prompt {
	return &Prompt{in: bufio.NewReader(in), out: out, fd: fd, isTerminal: term.IsTerminal, readPassword: term.ReadPassword}
}

// Line prints question and reads one line of visible input.
func (p *Prompt) Line(question string) (string, error) {
	_, _ = fmt.Fprint(p.out, question)
	return p.readLine()
}

// Secret prints question and reads one line without echo when the input is a
// terminal. On a pipe it reads the line as is (nothing is echoed there).
func (p *Prompt) Secret(question string) (string, error) {
	_, _ = fmt.Fprint(p.out, question)
	defer func() { _, _ = fmt.Fprintln(p.out) }()
	if p.fd >= 0 && p.isTerminal(p.fd) {
		b, err := p.readPassword(p.fd)
		if err != nil {
			return "", fmt.Errorf("read secret: %w", err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	return p.readLine()
}

// readLine reads up to a newline; a final line without one is accepted.
func (p *Prompt) readLine() (string, error) {
	line, err := p.in.ReadString('\n')
	switch {
	case err == nil, errors.Is(err, io.EOF) && line != "":
		return strings.TrimSpace(line), nil
	case errors.Is(err, io.EOF):
		return "", ErrNoInput
	}
	return "", fmt.Errorf("read answer: %w", err)
}
