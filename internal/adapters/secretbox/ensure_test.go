package secretbox

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func noEnv(string) string { return "" }

func TestEnsureKeyCreatesOneKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "secret.key")
	const processes = 8
	keys := make([][]byte, processes)
	var wg sync.WaitGroup
	for i := range processes {
		wg.Go(func() {
			key, err := EnsureKey(noEnv, path)
			if err != nil {
				t.Error(err)
			}
			keys[i] = key
		})
	}
	wg.Wait()
	for _, key := range keys {
		if len(key) != 32 || !bytes.Equal(key, keys[0]) {
			t.Fatal("two starts at the same time got different keys")
		}
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Errorf("left behind: %v, %v", entries, err)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, %v", info.Mode(), err)
	}
}

func TestEnsureKeyNeverReplacesAKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	if err := os.WriteFile(path, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureKey(noEnv, path); err == nil {
		t.Fatal("a damaged key was accepted")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "damaged" { // #nosec G304 -- a file of this test
		t.Errorf("the file was changed: %q, %v", raw, err)
	}
}

func TestEnsureKeyFromTheEnvironment(t *testing.T) {
	want := bytes.Repeat([]byte{5}, 32)
	path := filepath.Join(t.TempDir(), "secret.key")
	key, err := EnsureKey(func(string) string { return base64.RawStdEncoding.EncodeToString(want) }, path)
	if err != nil || !bytes.Equal(key, want) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("a key file was created although the environment has a key")
	}
}

func TestEnsureKeyErrors(t *testing.T) {
	if _, err := EnsureKey(noEnv, ""); err == nil {
		t.Error("an empty path was accepted")
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureKey(noEnv, filepath.Join(file, "secret.key")); err == nil {
		t.Error("a key was created below a file")
	}
}

func TestKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	first := &KeyFile{Getenv: noEnv, Path: path}
	if _, err := first.Open("v1:AAAA"); err == nil {
		t.Error("opened without a key")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("reading created a key")
	}
	sealed, err := first.Seal([]byte("cookies"))
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := (&KeyFile{Getenv: noEnv, Path: path}).Open(sealed); err != nil || string(plain) != "cookies" {
		t.Errorf("another process read %q, %v", plain, err)
	}
	if _, err := (&KeyFile{Path: filepath.Join(path, "below-a-file")}).Seal([]byte("x")); err == nil {
		t.Error("sealed without a key")
	}
}
