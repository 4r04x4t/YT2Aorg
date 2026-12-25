package secretbox

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSealOpenAndRejectTampering(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	box, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal([]byte("private proxy password"))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := box.Open(sealed)
	if err != nil || string(plain) != "private proxy password" {
		t.Fatalf("open = %q, %v", plain, err)
	}
	if _, err := box.Open(sealed + "x"); err == nil {
		t.Fatal("tampered ciphertext opened")
	}
	other, err := New(bytes.Repeat([]byte{8}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Open(sealed); err == nil {
		t.Fatal("ciphertext opened with a different key")
	}
}

func TestNewRequiresExactly32ByteKey(t *testing.T) {
	for _, key := range [][]byte{nil, make([]byte, 31), make([]byte, 33)} {
		if _, err := New(key); err == nil {
			t.Errorf("New accepted key length %d", len(key))
		}
	}
	if _, err := (*Box)(nil).Seal([]byte("secret")); err == nil {
		t.Fatal("nil box sealed a value")
	}
	if _, err := (*Box)(nil).Open("v1:"); err == nil {
		t.Fatal("nil box opened a value")
	}
}

func TestCreateAndLoadPrivateKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "master.key")
	if err := CreateKeyFile(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("key permissions = %o, want 600", info.Mode().Perm())
	}
	key, err := LoadKey(func(string) string { return "" }, path)
	if err != nil || len(key) != 32 {
		t.Fatalf("LoadKey length = %d, err = %v", len(key), err)
	}
	if err := CreateKeyFile(path); err == nil {
		t.Fatal("CreateKeyFile overwrote an existing key")
	}
	if err := CreateKeyFile(""); err == nil {
		t.Fatal("CreateKeyFile accepted an empty path")
	}
	if err := CreateKeyFile(filepath.Join(t.TempDir(), "missing", "key")); err == nil {
		t.Fatal("CreateKeyFile created a key under a missing parent")
	}
}

func TestLoadKeyPrefersEnvironmentAndRejectsBadEnvironmentKey(t *testing.T) {
	want := bytes.Repeat([]byte{9}, 32)
	encoded := base64.RawStdEncoding.EncodeToString(want)
	key, err := LoadKey(func(name string) string {
		if name == "YT2AORG_SECRET_KEY" {
			return encoded
		}
		return ""
	}, filepath.Join(t.TempDir(), "missing.key"))
	if err != nil || !bytes.Equal(key, want) {
		t.Fatalf("environment key = %x, err = %v", key, err)
	}
	if _, err := LoadKey(func(string) string { return "not-base64" }, "unused"); err == nil {
		t.Fatal("invalid environment key was ignored")
	}
	if _, err := LoadKey(nil, ""); err == nil {
		t.Fatal("LoadKey accepted an empty path")
	}
	if _, err := LoadKey(nil, filepath.Join(t.TempDir(), "missing.key")); err == nil {
		t.Fatal("LoadKey accepted a missing file")
	}
}

func TestLoadKeyRejectsAccessibleKeyFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not enforced on Windows")
	}
	path := filepath.Join(t.TempDir(), "master.key")
	if err := os.WriteFile(path, bytes.Repeat([]byte{1}, 32), 0o644); err != nil { //nolint:gosec // G306: intentionally insecure test fixture
		t.Fatal(err)
	}
	if _, err := LoadKey(func(string) string { return "" }, path); err == nil {
		t.Fatal("accessible key file was accepted")
	}
}

func TestLoadKeyRejectsNonRegularAndWrongLengthFiles(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadKey(nil, dir); err == nil {
		t.Fatal("directory was accepted as a key file")
	}
	path := filepath.Join(dir, "short.key")
	if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKey(nil, path); err == nil {
		t.Fatal("short key file was accepted")
	}
	if runtime.GOOS != "windows" {
		target := filepath.Join(dir, "target.key")
		if err := os.WriteFile(target, bytes.Repeat([]byte{1}, 32), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link.key")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadKey(nil, link); err == nil {
			t.Fatal("symlink key path was accepted")
		}
	}
}

func TestOpenRejectsMalformedEnvelopes(t *testing.T) {
	box, err := New(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, envelope := range []string{"", "v2:AAAA", "v1:!", "v1:AA"} {
		if _, err := box.Open(envelope); err == nil {
			t.Errorf("Open accepted malformed envelope %q", envelope)
		}
	}
}

func TestSealReportsRandomSourceFailure(t *testing.T) {
	box, err := New(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := box.seal(errorReader{}, []byte("secret")); err == nil {
		t.Fatal("Seal ignored nonce generation failure")
	}
}

func TestCreateKeyFileReportsWriteSyncAndCloseFailures(t *testing.T) {
	failures := []struct {
		name string
		file *fakeKeyFile
	}{
		{name: "write", file: &fakeKeyFile{writeErr: errors.New("write failure")}},
		{name: "sync", file: &fakeKeyFile{syncErr: errors.New("sync failure")}},
		{name: "close", file: &fakeKeyFile{closeErr: errors.New("close failure")}},
	}
	for _, test := range failures {
		t.Run(test.name, func(t *testing.T) {
			err := createKeyFile(filepath.Join(t.TempDir(), "master.key"), make([]byte, 32),
				func(string) (keyFile, error) { return test.file, nil })
			if err == nil {
				t.Fatal("CreateKeyFile ignored an I/O failure")
			}
		})
	}
}

type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, errors.New("random failure") }

type fakeKeyFile struct {
	writeErr error
	syncErr  error
	closeErr error
}

func (f *fakeKeyFile) Write([]byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return 32, nil
}

func (f *fakeKeyFile) Sync() error  { return f.syncErr }
func (f *fakeKeyFile) Close() error { return f.closeErr }

var _ io.Reader = errorReader{}
