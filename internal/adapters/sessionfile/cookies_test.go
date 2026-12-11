package sessionfile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWithCookieFileUsesPrivateFileAndCleansUp(t *testing.T) {
	workDir := filepath.Join(t.TempDir(), "work")
	cookies := []byte("# Netscape HTTP Cookie File\nexample.test\tTRUE\t/\tTRUE\t0\tSID\tsecret\n")
	var cookiePath string
	err := WithCookieFile(workDir, cookies, func(path string) error {
		cookiePath = path
		got, err := os.ReadFile(path) // #nosec G304 -- callback receives the fresh test file
		if err != nil {
			return err
		}
		if string(got) != string(cookies) {
			t.Fatal("temporary cookie content changed")
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("cookie file mode = %o, want 600", info.Mode().Perm())
		}
		dirInfo, err := os.Stat(filepath.Dir(path))
		if err != nil {
			return err
		}
		if runtime.GOOS != "windows" && dirInfo.Mode().Perm() != 0o700 {
			t.Fatalf("cookie directory mode = %o, want 700", dirInfo.Mode().Perm())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cookiePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cookie file still exists after callback: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(cookiePath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("private cookie directory still exists: %v", err)
	}
}

func TestWithCookieFileCleansUpWhenCallbackFails(t *testing.T) {
	want := errors.New("downloader failed")
	var path string
	err := WithCookieFile(t.TempDir(), []byte("cookies"), func(file string) error {
		path = file
		return want
	})
	if !errors.Is(err, want) {
		t.Fatalf("WithCookieFile error = %v, want callback error", err)
	}

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cookie file still exists after callback error: %v", err)
	}
}

func TestWithCookieFileDoesNotExposePathsInFilesystemErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "private-parent")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := WithCookieFile(filepath.Join(file, "cookies"), []byte("cookies"), func(string) error {
		t.Fatal("callback ran without a cookie file")
		return nil
	})
	if err == nil || strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "private-parent") {
		t.Fatalf("filesystem error leaks path or was missing: %v", err)
	}
}
