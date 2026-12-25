package ytdlp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func openHTTPInput(t *testing.T) (*httpInput, string) {
	t.Helper()
	input, err := newHTTPInput()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = input.Close() })
	if err := input.attach(&exec.Cmd{}); err != nil {
		t.Fatal(err)
	}
	args := input.args()
	return input.(*httpInput), args[len(args)-1]
}

func request(t *testing.T, method, address, host string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	response, err := client.Do(req) //nolint:gosec // G704: loopback address of this test
	if err != nil {
		return nil
	}
	return response
}

func TestHTTPInputRejectsStrangers(t *testing.T) {
	t.Parallel()
	input, address := openHTTPInput(t)
	if !strings.HasPrefix(address, "http://127.0.0.1:") || len(address) < 80 {
		t.Fatalf("address = %q", address)
	}
	for name, response := range map[string]*http.Response{
		"wrong token":  request(t, http.MethodGet, address[:len(address)-1]+"x", ""),
		"no token":     request(t, http.MethodGet, strings.TrimSuffix(address, input.token), ""),
		"wrong method": request(t, http.MethodPost, address, ""),
		"wrong host":   request(t, http.MethodGet, address, "attacker.test"),
	} {
		if response == nil || response.StatusCode != http.StatusNotFound {
			t.Errorf("%s: response = %+v", name, response)
			continue
		}
		_ = response.Body.Close()
	}
}

func TestHTTPInputServesOneReaderOnly(t *testing.T) {
	t.Parallel()
	input, address := openHTTPInput(t)
	response := request(t, http.MethodGet, address, "")
	if response == nil || response.StatusCode != http.StatusOK {
		t.Fatalf("response = %+v", response)
	}
	defer func() { _ = response.Body.Close() }()
	w, err := input.writer(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, "media"); err != nil {
		t.Fatal(err)
	}
	// The bytes arrive while the response is still open.
	first := make([]byte, 5)
	if _, err := io.ReadFull(response.Body, first); err != nil || string(first) != "media" {
		t.Fatalf("read %q, %v", first, err)
	}
	if second := request(t, http.MethodGet, address, ""); second != nil {
		_ = second.Body.Close()
		if second.StatusCode == http.StatusOK {
			t.Error("a second client got the input")
		}
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	if rest, err := io.ReadAll(response.Body); err != nil || len(rest) != 0 {
		t.Errorf("end of input = %q, %v", rest, err)
	}
	if _, err := w.Write([]byte("late")); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("write after the end = %v", err)
	}
}

func TestHTTPInputNoticesALostReader(t *testing.T) {
	t.Parallel()
	input, address := openHTTPInput(t)
	response := request(t, http.MethodGet, address, "")
	if response == nil {
		t.Fatal("no response")
	}
	w, err := input.writer(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	deadline := time.Now().Add(30 * time.Second)
	for err == nil && time.Now().Before(deadline) {
		_, err = w.Write(make([]byte, 1<<16))
	}
	if err == nil {
		t.Error("writes to a closed reader do not fail")
	}
}

func TestHTTPInputStopsWaiting(t *testing.T) {
	t.Parallel()
	input, _ := openHTTPInput(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := input.writer(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v", err)
	}
	if err := errors.Join(input.Close(), input.Close()); err != nil {
		t.Errorf("close = %v", err)
	}
	if _, err := input.writer(t.Context()); err == nil {
		t.Error("a closed input still waits for ffmpeg")
	}
}

func TestStdinInputWithoutProcess(t *testing.T) {
	t.Parallel()
	if err := new(stdinInput).Close(); err != nil {
		t.Error(err)
	}
	if err := new(stdinInput).attach(&exec.Cmd{Stdin: strings.NewReader("")}); err == nil {
		t.Error("an input that is already connected was accepted")
	}
}
