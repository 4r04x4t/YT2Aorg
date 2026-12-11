package sessionfile

import (
	"errors"
	"io"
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

func TestWithCookieFileRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name     string
		workDir  string
		cookies  []byte
		callback func(string) error
	}{
		{name: "missing directory", cookies: []byte("cookies"), callback: func(string) error { return nil }},
		{name: "missing data", workDir: t.TempDir(), callback: func(string) error { return nil }},
		{name: "missing callback", workDir: t.TempDir(), cookies: []byte("cookies")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := withCookieFile(test.workDir, test.cookies, test.callback, &fakeCookieFiles{}); err == nil {
				t.Fatal("invalid cookie file request succeeded")
			}
		})
	}
}

func TestWithCookieFileReportsFilesystemFailures(t *testing.T) {
	failure := errors.New("operation failed")
	tests := []struct {
		name       string
		configure  func(*fakeCookieFiles)
		wantRemove bool
		wantRun    bool
		wantError  error
	}{
		{name: "create work directory", configure: func(files *fakeCookieFiles) { files.mkdirAllErr = failure }, wantError: failure},
		{name: "create private directory", configure: func(files *fakeCookieFiles) { files.mkdirTempErr = failure }, wantError: failure},
		{name: "create cookie file", configure: func(files *fakeCookieFiles) { files.openErr = failure }, wantRemove: true, wantError: failure},
		{name: "write cookie file", configure: func(files *fakeCookieFiles) { files.file.writeErr = failure }, wantRemove: true, wantError: failure},
		{name: "short cookie write", configure: func(files *fakeCookieFiles) { files.file.shortWrite = true }, wantRemove: true, wantError: io.ErrShortWrite},
		{name: "sync cookie file", configure: func(files *fakeCookieFiles) { files.file.syncErr = failure }, wantRemove: true, wantError: failure},
		{name: "close cookie file", configure: func(files *fakeCookieFiles) { files.file.closeErr = failure }, wantRemove: true, wantError: failure},
		{name: "remove private directory", configure: func(files *fakeCookieFiles) { files.removeErr = failure }, wantRemove: true, wantRun: true, wantError: failure},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			files := &fakeCookieFiles{file: &fakeCookieFile{}}
			test.configure(files)
			ran := false
			err := withCookieFile("work", []byte("cookies"), func(string) error {
				ran = true
				return nil
			}, files)
			if !errors.Is(err, test.wantError) {
				t.Fatalf("error = %v, want %v", err, test.wantError)
			}
			if ran != test.wantRun {
				t.Fatalf("callback ran = %v, want %v", ran, test.wantRun)
			}
			if (files.removeCalls > 0) != test.wantRemove {
				t.Fatalf("remove calls = %d, want remove %v", files.removeCalls, test.wantRemove)
			}
		})
	}
}

type fakeCookieFiles struct {
	mkdirAllErr  error
	mkdirTempErr error
	openErr      error
	removeErr    error
	file         *fakeCookieFile
	removeCalls  int
}

func (f *fakeCookieFiles) mkdirAll(string, os.FileMode) error {
	return f.mkdirAllErr
}

func (f *fakeCookieFiles) mkdirTemp(string, string) (string, error) {
	return "private", f.mkdirTempErr
}

func (f *fakeCookieFiles) openFile(string, int, os.FileMode) (cookieFile, error) {
	return f.file, f.openErr
}

func (f *fakeCookieFiles) removeAll(string) error {
	f.removeCalls++
	return f.removeErr
}

type fakeCookieFile struct {
	writeErr   error
	syncErr    error
	closeErr   error
	shortWrite bool
}

func (f *fakeCookieFile) Write(data []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	if f.shortWrite {
		return len(data) - 1, nil
	}
	return len(data), nil
}

func (f *fakeCookieFile) Sync() error {
	return f.syncErr
}

func (f *fakeCookieFile) Close() error {
	return f.closeErr
}
