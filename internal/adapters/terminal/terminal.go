// Package terminal implements cli.Prompt: it reads answers from standard
// input and, when that is a terminal, reads secrets without echoing them.
package terminal

import (
	"bufio"
	"context"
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
	// remember returns a function that gives the terminal its present settings
	// back.
	remember func(fd int) (restore func() error, err error)
}

// New returns a Prompt. fd is the file descriptor of in, used to hide secret
// input when it is a terminal; pass -1 when in is not a file.
func New(in io.Reader, out io.Writer, fd int) *Prompt {
	return &Prompt{in: bufio.NewReader(in), out: out, fd: fd, isTerminal: term.IsTerminal,
		readPassword: term.ReadPassword, remember: rememberTerminal}
}

func rememberTerminal(fd int) (func() error, error) {
	state, err := term.GetState(fd)
	if err != nil {
		return nil, err
	}
	return func() error { return term.Restore(fd, state) }, nil
}

// Line prints question and reads one line of visible input. It returns the
// error of ctx as soon as ctx is cancelled.
func (p *Prompt) Line(ctx context.Context, question string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	_, _ = fmt.Fprint(p.out, question)
	return answer(ctx, p.readLine)
}

// Secret prints question and reads one line without echo when the input is a
// terminal. On a pipe it reads the line as is (nothing is echoed there). It
// returns the error of ctx as soon as ctx is cancelled.
func (p *Prompt) Secret(ctx context.Context, question string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	_, _ = fmt.Fprint(p.out, question)
	defer func() { _, _ = fmt.Fprintln(p.out) }()
	if p.fd < 0 || !p.isTerminal(p.fd) {
		return answer(ctx, p.readLine)
	}
	restore, err := p.remember(p.fd)
	if err != nil {
		return "", fmt.Errorf("read secret: %w", err)
	}
	secret, err := answer(ctx, func() (string, error) {
		b, err := p.readPassword(p.fd)
		return strings.TrimSpace(string(b)), err
	})
	switch {
	case ctx.Err() != nil:
		return "", errors.Join(ctx.Err(), restore())
	case err != nil:
		return "", fmt.Errorf("read secret: %w", err)
	}
	return secret, nil
}

// answer returns what read returns, or the error of ctx when that ends first.
// Nothing can interrupt a read from a terminal, so it then stays behind. That
// is why no question follows a cancelled one, and the program is about to end.
func answer(ctx context.Context, read func() (string, error)) (string, error) {
	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		text, err := read()
		done <- result{text, err}
	}()
	select {
	case r := <-done:
		return r.text, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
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
