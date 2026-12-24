package iarchive

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestReplaceOneFile(t *testing.T) {
	var mu sync.Mutex
	files := map[string][]byte{"v1.mp4": []byte("old"), "v1.info.json": []byte("{}")}
	puts := []http.Header{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPut {
			body, _ := io.ReadAll(r.Body)
			puts = append(puts, r.Header.Clone())
			if r.URL.Path != "/item/v1.mp4" {
				t.Errorf("PUT %s", r.URL.Path)
			}
			if r.Header.Get("X-Archive-Keep-Old-Version") == "1" {
				files["history/files/v1.mp4.~1~"] = files["v1.mp4"]
			}
			files["v1.mp4"] = body
			return
		}
		type f struct{ Name, MD5, Size string }
		var list []map[string]string
		for n, b := range files {
			s := md5.Sum(b)
			x := f{n, hex.EncodeToString(s[:]), strconv.Itoa(len(b))}
			list = append(list, map[string]string{"name": x.Name, "md5": x.MD5, "size": x.Size, "source": "original"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]string{"identifier": "item"}, "files": list})
	}))
	defer srv.Close()
	c, err := New(Credentials{AccessKey: "a", SecretKey: "b"}, WithHTTPClient(srv.Client()), WithArchiveURL(srv.URL), WithS3URL(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, text string) domain.File {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return domain.File{Name: "v1.mp4", Path: p}
	}
	if _, err := c.HoldsOriginal(context.Background(), "item", write("other", "xxx")); !errors.Is(err, ErrOtherOriginal) {
		t.Errorf("another original: %v", err)
	}
	if err := c.Replace(context.Background(), "item", write("n", "new!"), 3, "00000000000000000000000000000000"); !errors.Is(err, ErrOtherOriginal) || len(puts) != 0 {
		t.Errorf("wrong old checksum: %v, %d uploads", err, len(puts))
	}
	sum, err := c.HoldsOriginal(context.Background(), "item", write("same", "old"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Replace(context.Background(), "item", write("n", "new!"), 3, sum); err != nil {
		t.Fatal(err)
	}
	if len(puts) != 1 || string(files["v1.mp4"]) != "new!" || string(files["history/files/v1.mp4.~1~"]) != "old" || puts[0].Get("X-Amz-Auto-Make-Bucket") != "" {
		t.Errorf("files %q, headers %v", files, puts)
	}
	for k := range puts[0] {
		if len(k) > 14 && k[:14] == "X-Archive-Meta" {
			t.Errorf("metadata was sent: %s", k)
		}
	}
}
