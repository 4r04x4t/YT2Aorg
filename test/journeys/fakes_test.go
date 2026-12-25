//go:build journeys && linux

package journeys

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The tests in this file check the fakes. A journey that is expected to fail
// proves nothing when the fake is what does not work.

// TestFakeArchive checks the behaviour that makes archive.org difficult.
func TestFakeArchive(t *testing.T) {
	journey(t, time.Minute, func(w *world) {
		w.archive.listDelay, w.archive.sumDelay, w.archive.busy = time.Second, 2*time.Second, 1
		create := map[string]string{"X-Amz-Auto-Make-Bucket": "1", "X-Archive-Meta-Collection": collection, "X-Archive-Meta01-Subject": "uri(%C3%A1)"}
		for _, step := range []struct {
			what   string
			header map[string]string
			body   io.Reader
			want   int
		}{
			{"a busy server", create, strings.NewReader("abc"), http.StatusServiceUnavailable},
			{"an item that does not exist", nil, strings.NewReader("abc"), http.StatusNotFound},
			{"a body of unknown length", create, io.MultiReader(strings.NewReader("abc")), http.StatusLengthRequired},
			{"another user's collection", map[string]string{"X-Amz-Auto-Make-Bucket": "1", "X-Archive-Meta-Collection": "nasa"}, strings.NewReader("abc"), http.StatusForbidden},
			{"a wrong checksum", map[string]string{"X-Amz-Auto-Make-Bucket": "1", "X-Archive-Meta-Collection": collection, "Content-MD5": strings.Repeat("0", 32)}, strings.NewReader("abc"), http.StatusBadRequest},
			{"a new item", create, strings.NewReader("abc"), http.StatusOK},
		} {
			if got := putFile(t, "fake-item/a.mp4", step.header, step.body); got != step.want {
				t.Errorf("%s: HTTP %d, want %d", step.what, got, step.want)
			}
		}
		if got := getMetadata(t); got != "{}" {
			t.Errorf("a new item is listed at once: %s", got)
		}
		time.Sleep(1200 * time.Millisecond)
		w.expect("the listing", getMetadata(t), `"name":"a.mp4"`, `"size":"3"`, "fake-item_meta.xml", "__ia_thumb.jpg")
		const sum = "900150983cd24fb0d6963f7d28e17f72" // of "abc"
		if strings.Contains(getMetadata(t), sum) {
			t.Error("the checksum is listed as early as the size")
		}
		time.Sleep(time.Second)
		w.expect("the listing later", getMetadata(t), sum)

		breakUpload(t, "broken-item/b.mp4")
		w.eventually(5*time.Second, "an item without the file that broke off", func() error {
			if names := w.archive.stored("broken-item"); names == nil || len(names) > 0 {
				return fmt.Errorf("the item has %v", names)
			}
			return nil
		})
	})
}

func putFile(t *testing.T, path string, header map[string]string, body io.Reader) int {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, "https://"+s3Host+"/"+path, body)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range header {
		request.Header.Set(key, value)
	}
	request.Header.Set("Authorization", "LOW "+accessKey+":"+secretKey)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	return response.StatusCode
}

// breakUpload starts a PUT and cuts the connection in the middle.
func breakUpload(t *testing.T, path string) {
	t.Helper()
	connection, err := tls.Dial("tcp", s3Host+":443", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(connection, "PUT /%s HTTP/1.1\r\nHost: %s\r\nContent-Length: 8\r\nAuthorization: LOW %s:%s\r\n"+
		"X-Amz-Auto-Make-Bucket: 1\r\nX-Archive-Meta-Collection: %s\r\n\r\nhalf", path, s3Host, accessKey, secretKey, collection)
	if err := errors.Join(err, connection.Close()); err != nil {
		t.Fatal(err)
	}
}

func getMetadata(t *testing.T) string {
	t.Helper()
	response, err := http.Get("https://" + archiveHost + "/metadata/fake-item")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// TestFakeStream downloads the fake live stream with yt-dlp alone: while it
// runs, from its beginning to its end, and afterwards as a finished video.
func TestFakeStream(t *testing.T) {
	journey(t, 3*time.Minute, func(w *world) {
		w.site.goLive("fakeStream1", "Live")
		for _, format := range []string{"V+A", "bv+ba"} {
			target := filepath.Join(w.dir, format+".mp4")
			cmd := exec.CommandContext(t.Context(), "yt-dlp", "--ignore-config", "--no-progress", "--live-from-start",
				"-f", format, "-o", target, watchURL("fakeStream1")) // #nosec G204 -- fixed arguments
			cmd.Env = w.userEnvironment()
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("yt-dlp -f %s: %v\n%s", format, err, out)
			}
			if tracks, err := inspect(target); err != nil || len(tracks) != 2 {
				t.Errorf("%s: tracks %v, %v", format, tracks, err)
			}
			if err := wholeStream([]string{target}); err != nil {
				t.Errorf("%s: %v", format, err)
			}
		}
		if n := w.site.count("media fakeStream1"); n != 2 {
			t.Errorf("the finished video was asked for %d times, want once each for picture and sound", n)
		}
		checkPipe(w, liveVideo)
		checkPipe(w, liveAudio)
	})
}

// checkPipe reads a file as a recorder does that gets it from yt-dlp: from the
// beginning to the end, without going back. YouTube's files allow that.
func checkPipe(w *world, name string) {
	w.t.Helper()
	file, err := os.Open(filepath.Join(w.kit, mediaDir, name)) // #nosec G304 -- file of the kit
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	cmd := exec.CommandContext(w.t.Context(), "ffmpeg", "-v", "error", "-xerror", "-i", "pipe:0", "-c", "copy", "-f", "matroska", os.DevNull, "-y") // #nosec G204 -- fixed arguments
	cmd.Stdin = file
	if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
		w.t.Errorf("read %s from a pipe: %v\n%s", name, err, out)
	}
}

// TestIsolation tries to reach a real address the way a program would, and
// looks for settings of the developer that got into the sandbox.
func TestIsolation(t *testing.T) {
	journey(t, time.Minute, func(*world) {
		for _, variable := range os.Environ() {
			name, _, _ := strings.Cut(variable, "=")
			if !slices.Contains([]string{"PATH", "HOME", "TMPDIR", "LANG", sandboxEnv, kitEnv}, name) {
				t.Errorf("the sandbox inherits %s", name)
			}
		}
		dialer := net.Dialer{Timeout: 2 * time.Second}
		// TEST-NET-3 belongs to nobody, so this is harmless even without a sandbox.
		connection, err := dialer.DialContext(t.Context(), "tcp", "203.0.113.1:443")
		if err == nil {
			_ = connection.Close()
			t.Fatal("a connection left the sandbox")
		}
		if !strings.Contains(err.Error(), "unreachable") {
			t.Errorf("the network answers: %v", err)
		}
	})
}
