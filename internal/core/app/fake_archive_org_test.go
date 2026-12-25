package app

// A small archive.org on loopback, for tests with the real client.

import (
	"context"
	"crypto/md5" // #nosec G501
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
)

type probeFile struct{ Name, Size, MD5 string }

type probeIA struct {
	mu    sync.Mutex
	files map[string][]probeFile
	// refuse, when set, may answer a PUT instead of storing the file.
	refuse func(w http.ResponseWriter, name string) bool
	puts   []string
	// busy answers every look-up with "503 SlowDown".
	busy bool
	// down answers every look-up with a bare 503.
	down bool
}

func (f *probeIA) setDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

func (f *probeIA) setBusy(busy bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.busy = busy
}

func (f *probeIA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPut:
		f.put(w, r)
	case r.URL.Query().Has("check_limit"):
		fmt.Fprint(w, `{"over_limit":0}`)
	default:
		f.lookup(w, r)
	}
}

func (f *probeIA) lookup(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if f.busy {
		probeSlowDown(w, "")
		return
	}
	if r.URL.Path == "/advancedsearch.php" {
		fmt.Fprint(w, `{"response":{"numFound":0,"start":0,"docs":[]}}`)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/metadata/")
	if len(f.files[id]) == 0 {
		fmt.Fprint(w, `{}`)
		return
	}
	list := []map[string]string{}
	for _, file := range f.files[id] {
		list = append(list, map[string]string{"name": file.Name, "size": file.Size, "md5": file.MD5})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{}, "files": list})
}

func (f *probeIA) put(w http.ResponseWriter, r *http.Request) {
	id, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.puts = append(f.puts, id+"/"+name)
	refuse := f.refuse
	f.mu.Unlock()
	if refuse != nil && refuse(w, name) {
		return
	}
	sum := md5.Sum(body) // #nosec G401
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files == nil {
		f.files = map[string][]probeFile{}
	}
	f.files[id] = append(f.files[id], probeFile{name, fmt.Sprint(len(body)), hex.EncodeToString(sum[:])})
}

func (f *probeIA) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.puts)
}

func probeSlowDown(w http.ResponseWriter, resource string) {
	w.WriteHeader(http.StatusServiceUnavailable)
	fmt.Fprint(w, `<Error><Code>SlowDown</Code><Message>Please reduce your request rate.</Message><Resource>`+
		resource+`</Resource></Error>`)
}

func probeSpam(w http.ResponseWriter) {
	probeSlowDown(w, "Your upload of x from username someone@example.com appears to be spam.")
}

func probeClient(t *testing.T, f *probeIA, policy iarchive.RetryPolicy, more ...iarchive.Option) *iarchive.Client {
	t.Helper()
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	client, err := iarchive.New(iarchive.Credentials{AccessKey: "probeaccess", SecretKey: "probesecret"},
		append(more, iarchive.WithArchiveURL(srv.URL), iarchive.WithS3URL(srv.URL), iarchive.WithHTTPClient(srv.Client()),
			iarchive.WithSleep(func(ctx context.Context, _ time.Duration) error { return ctx.Err() }),
			iarchive.WithIdentifier(testIdentifier), iarchive.WithRetry(policy))...)
	if err != nil {
		t.Fatal(err)
	}
	return client
}
