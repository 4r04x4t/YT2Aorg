package ytdlp

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestNewDefaultsBinary(t *testing.T) {
	if got := New(Options{}).opts.Binary; got != "yt-dlp" {
		t.Errorf("Binary = %q, want yt-dlp", got)
	}
}

func TestRunPassesArgumentsWithoutShell(t *testing.T) {
	r, f := newFake(t, fakeConfig{Default: fakeResponse{Stdout: "ok"}}, Options{})
	args := []string{"--flag", "$(touch pwned)", "; rm -rf /", "--", "https://example.com/?a=1&b=`x`"}
	out, err := r.run(context.Background(), runCall{args: args})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "ok" {
		t.Errorf("stdout = %q", out)
	}
	if got := f.calls(); len(got) != 1 || !reflect.DeepEqual(got[0], args) {
		t.Errorf("calls = %q, want %q", got, args)
	}
}

func TestRunPassesEnvironment(t *testing.T) {
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{EchoEnv: "YT2AORG_TEST_VALUE"}},
		Options{Env: []string{"YT2AORG_TEST_VALUE=hello"}})
	out, err := r.run(context.Background(), runCall{args: []string{"--", "u"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "hello" {
		t.Errorf("stdout = %q, want hello", out)
	}
}

func TestRunDoesNotInheritApplicationSecrets(t *testing.T) {
	t.Setenv("YT2AORG_TELEGRAM_TOKEN", "telegram-secret")
	t.Setenv("IA_ACCESS_KEY_ID", "archive-access")
	t.Setenv("IA_SECRET_ACCESS_KEY", "archive-secret")
	for _, key := range []string{
		"YT2AORG_TELEGRAM_TOKEN", "IA_ACCESS_KEY_ID", "IA_SECRET_ACCESS_KEY",
	} {
		r, _ := newFake(t, fakeConfig{Default: fakeResponse{EchoEnv: key}}, Options{})
		out, err := r.run(context.Background(), runCall{args: []string{"--", "u"}})
		if err != nil {
			t.Fatal(err)
		}
		if len(out) != 0 {
			t.Fatalf("child inherited %s", key)
		}
	}
}

func TestRunMissingBinary(t *testing.T) {
	r := New(Options{Binary: "/nonexistent/yt-dlp-missing"})
	_, err := r.run(context.Background(), runCall{args: []string{"--", "u"}})
	if err == nil || !strings.Contains(err.Error(), "start yt-dlp") {
		t.Fatalf("err = %v, want start error", err)
	}
	// Unix reports a missing file; Windows reports a failed executable lookup.
	if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("err = %v, want wrapped fs.ErrNotExist or exec.ErrNotFound", err)
	}
}

func TestRunClassifiesAndRedacts(t *testing.T) {
	stderr := "WARNING: retrying\nERROR: [youtube] abc: Sign in to confirm you’re not a bot. via socks5://bob:hunter2@proxy.example:1080\n"
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stderr: stderr, Exit: 1}}, Options{})
	red := newRedactor(domain.FetchOptions{Proxy: "socks5://bob:hunter2@proxy.example:1080"})
	_, err := r.run(context.Background(), runCall{args: []string{"--", "u"}, redactor: red})
	if !errors.Is(err, domain.ErrBotCheck) {
		t.Fatalf("err = %v, want ErrBotCheck", err)
	}
	var ytErr *Error
	if !errors.As(err, &ytErr) {
		t.Fatalf("err = %T, want *Error", err)
	}
	if ytErr.ExitCode != 1 {
		t.Errorf("ExitCode = %d", ytErr.ExitCode)
	}
	if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "bob") {
		t.Errorf("error leaks proxy credentials: %v", err)
	}
	if !strings.Contains(ytErr.Message, "Sign in to confirm") {
		t.Errorf("Message = %q, want original text", ytErr.Message)
	}
}

// Redaction must happen before truncation, or a secret that straddles
// maxMessage leaks its prefix.
func TestFailureRedactsBeforeTruncating(t *testing.T) {
	const proxy = "http://user:s3cretPassw0rd@proxy.example:8080" //nolint:gosec // G101: fake credentials under test
	red := newRedactor(domain.FetchOptions{Proxy: proxy})
	r := New(Options{})
	for pad := maxMessage - 60; pad <= maxMessage; pad++ {
		stderr := "ERROR: " + strings.Repeat("x", pad) + " proxy " + proxy + " failed; Cookie: SID=abcdef0123456789\n"
		msg := r.failure(errors.New("exit status 1"), stderr, red).Error()
		for _, leak := range []string{"s3cr", "user:", "SID=ab"} {
			if strings.Contains(msg, leak) {
				t.Fatalf("pad %d: message leaks %q: …%s", pad, leak, msg[max(0, len(msg)-80):])
			}
		}
	}
}

func TestRunUnclassifiedFailure(t *testing.T) {
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stderr: "ERROR: weird\n", Exit: 2}}, Options{})
	_, err := r.run(context.Background(), runCall{args: []string{"--", "u"}})
	var ytErr *Error
	if !errors.As(err, &ytErr) || ytErr.Kind != nil || ytErr.ExitCode != 2 || ytErr.Message != "weird" {
		t.Fatalf("err = %#v", err)
	}
}

func TestRunFailureWithoutStderr(t *testing.T) {
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Exit: 3}}, Options{})
	_, err := r.run(context.Background(), runCall{args: []string{"--", "u"}})
	var ytErr *Error
	if !errors.As(err, &ytErr) || ytErr.ExitCode != 3 || !strings.Contains(ytErr.Message, "exit status 3") {
		t.Fatalf("err = %#v", err)
	}
}

func TestRunStreamsLines(t *testing.T) {
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Stdout: "a\nb\r\nlast"}}, Options{})
	var lines []string
	out, err := r.run(context.Background(), runCall{args: []string{"--", "u"}, onLine: func(l string) { lines = append(lines, l) }})
	if err != nil {
		t.Fatal(err)
	}
	if out != nil {
		t.Errorf("stdout = %q, want nil when streaming", out)
	}
	if want := []string{"a", "b", "last"}; !reflect.DeepEqual(lines, want) {
		t.Errorf("lines = %q, want %q", lines, want)
	}
}

func TestRunCancel(t *testing.T) {
	r, _ := newFake(t, fakeConfig{Default: fakeResponse{Sleep: "30s"}}, Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := r.run(ctx, runCall{args: []string{"--", "u"}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("run took %v after cancel", d)
	}
}

func TestLineWriter(t *testing.T) {
	var got []string
	w := &lineWriter{fn: func(s string) { got = append(got, s) }}
	for _, chunk := range []string{"he", "llo\nwor", "ld\r\n\nx"} {
		if n, err := w.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	w.flush()
	w.flush()
	if want := []string{"hello", "world", "", "x"}; !reflect.DeepEqual(got, want) {
		t.Errorf("lines = %q, want %q", got, want)
	}
}

func TestTailBuffer(t *testing.T) {
	b := &tailBuffer{limit: 5}
	for _, s := range []string{"abc", "defg", "hi"} {
		if _, err := b.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	if got := b.String(); got != "efghi" {
		t.Errorf("String() = %q, want efghi", got)
	}
}
