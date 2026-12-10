package terminal

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestLineAndSecretFromPipe(t *testing.T) {
	var out bytes.Buffer
	p := New(strings.NewReader("ACCESS\r\nSECRET\n"), &out, -1)
	line, err := p.Line("Access key: ")
	if err != nil || line != "ACCESS" {
		t.Fatalf("Line = %q, %v", line, err)
	}
	secret, err := p.Secret("Secret: ")
	if err != nil || secret != "SECRET" {
		t.Fatalf("Secret = %q, %v", secret, err)
	}
	if got := out.String(); got != "Access key: Secret: \n" || strings.Contains(got, "SECRET") {
		t.Errorf("output = %q", got)
	}
}

func TestLastLineWithoutNewline(t *testing.T) {
	p := New(strings.NewReader("y"), &bytes.Buffer{}, -1)
	if got, err := p.Line("? "); err != nil || got != "y" {
		t.Fatalf("Line = %q, %v", got, err)
	}
}

func TestEOF(t *testing.T) {
	p := New(strings.NewReader(""), &bytes.Buffer{}, -1)
	if _, err := p.Line("? "); !errors.Is(err, ErrNoInput) {
		t.Fatalf("err = %v", err)
	}
	if _, err := p.Secret("? "); !errors.Is(err, ErrNoInput) {
		t.Fatalf("err = %v", err)
	}
}

func TestReadSecretUsesTerminalWhenAvailable(t *testing.T) {
	var out bytes.Buffer
	p := New(strings.NewReader("ignored\n"), &out, 99)
	p.isTerminal = func(int) bool { return true }
	p.readPassword = func(fd int) ([]byte, error) {
		if fd != 99 {
			t.Errorf("fd = %d", fd)
		}
		return []byte(" hidden "), nil
	}
	got, err := p.Secret("Secret: ")
	if err != nil || got != "hidden" {
		t.Fatalf("Secret = %q, %v", got, err)
	}
	p.readPassword = func(int) ([]byte, error) { return nil, errors.New("tty gone") }
	if _, err := p.Secret("Secret: "); err == nil {
		t.Fatal("want error")
	}
}
