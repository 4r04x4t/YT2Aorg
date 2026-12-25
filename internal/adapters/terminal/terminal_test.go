package terminal

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestLineAndSecretFromPipe(t *testing.T) {
	var out bytes.Buffer
	p := New(strings.NewReader("ACCESS\r\nSECRET\n"), &out, -1)
	line, err := p.Line(t.Context(), "Access key: ")
	if err != nil || line != "ACCESS" {
		t.Fatalf("Line = %q, %v", line, err)
	}
	secret, err := p.Secret(t.Context(), "Secret: ")
	if err != nil || secret != "SECRET" {
		t.Fatalf("Secret = %q, %v", secret, err)
	}
	if got := out.String(); got != "Access key: Secret: \n" || strings.Contains(got, "SECRET") {
		t.Errorf("output = %q", got)
	}
}

func TestLastLineWithoutNewline(t *testing.T) {
	p := New(strings.NewReader("y"), &bytes.Buffer{}, -1)
	if got, err := p.Line(t.Context(), "? "); err != nil || got != "y" {
		t.Fatalf("Line = %q, %v", got, err)
	}
}

func TestEOF(t *testing.T) {
	p := New(strings.NewReader(""), &bytes.Buffer{}, -1)
	if _, err := p.Line(t.Context(), "? "); !errors.Is(err, ErrNoInput) {
		t.Fatalf("err = %v", err)
	}
	if _, err := p.Secret(t.Context(), "? "); !errors.Is(err, ErrNoInput) {
		t.Fatalf("err = %v", err)
	}
}

func TestReadSecretUsesTerminalWhenAvailable(t *testing.T) {
	var out bytes.Buffer
	p := New(strings.NewReader("ignored\n"), &out, 99)
	p.isTerminal = func(int) bool { return true }
	p.remember = func(int) (func() error, error) { return func() error { return nil }, nil }
	p.readPassword = func(fd int) ([]byte, error) {
		if fd != 99 {
			t.Errorf("fd = %d", fd)
		}
		return []byte(" hidden "), nil
	}
	got, err := p.Secret(t.Context(), "Secret: ")
	if err != nil || got != "hidden" {
		t.Fatalf("Secret = %q, %v", got, err)
	}
	p.readPassword = func(int) ([]byte, error) { return nil, errors.New("tty gone") }
	if _, err := p.Secret(t.Context(), "Secret: "); err == nil {
		t.Fatal("want error")
	}
}

// Ctrl+C is a signal that only cancels a context, so a read that waits for the
// user would go on until Enter. The question must end at once, and a terminal
// must show again what is typed.
func TestCancelledQuestionReturnsAtOnce(t *testing.T) {
	t.Parallel()

	for name, ask := range map[string]func(*Prompt, context.Context) (string, error){
		"line":             func(p *Prompt, ctx context.Context) (string, error) { return p.Line(ctx, "Access key: ") },
		"secret on a pipe": func(p *Prompt, ctx context.Context) (string, error) { return p.Secret(ctx, "Secret key: ") },
		"hidden secret": func(p *Prompt, ctx context.Context) (string, error) {
			p.fd, p.isTerminal = 99, func(int) bool { return true }
			return p.Secret(ctx, "Secret key: ")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			in, typed := io.Pipe()
			defer func() { _ = typed.Close() }()
			p := New(in, io.Discard, -1)
			hidden := false
			restored := make(chan bool, 1)
			reading := make(chan struct{})
			p.remember = func(int) (func() error, error) {
				hidden = true
				return func() error { restored <- true; return nil }, nil
			}
			p.readPassword = func(int) ([]byte, error) {
				close(reading)
				_, err := io.ReadAll(in)
				return nil, err
			}
			ctx, cancel := context.WithCancel(t.Context())
			ended := make(chan error, 1)
			go func() {
				_, err := ask(p, ctx)
				ended <- err
			}()
			if name == "hidden secret" {
				<-reading
			}
			cancel()
			select {
			case err := <-ended:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("err = %v, want %v", err, context.Canceled)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the question still waits for an answer")
			}
			if hidden && len(restored) != 1 {
				t.Error("the terminal still hides what is typed")
			}
			if hidden != (name == "hidden secret") {
				t.Errorf("hidden = %t", hidden)
			}
			// No further question is asked.
			if _, err := p.Line(ctx, "? "); !errors.Is(err, context.Canceled) {
				t.Errorf("next question: %v", err)
			}
		})
	}
}

func TestSecretNeedsATerminalThatCanBeRestored(t *testing.T) {
	t.Parallel()

	p := New(strings.NewReader(""), io.Discard, 99)
	p.isTerminal = func(int) bool { return true }
	p.remember = func(int) (func() error, error) { return nil, errors.New("tty gone") }
	p.readPassword = func(int) ([]byte, error) {
		t.Error("the secret was read")
		return nil, nil
	}
	if _, err := p.Secret(t.Context(), "Secret key: "); err == nil {
		t.Error("want error")
	}
}
