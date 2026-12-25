package wire

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFoldersOfAnInstallerAreFound(t *testing.T) {
	name := "yt2aorg-test-tool"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	first, added := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(added, name), []byte("x"), 0o700); err != nil { // #nosec G306 -- a program
		t.Fatal(err)
	}
	t.Setenv("PATH", first)
	w := &wiring{}
	w.sys.Host.NewFolders = func() []string { return []string{first + string(filepath.Separator), "relative", "", added, added} }
	for range 2 {
		wantErr(t, "extend", w.extendPath(), nil)
		wantEqual(t, "PATH", os.Getenv("PATH"), first+string(os.PathListSeparator)+added)
	}
	found, err := exec.LookPath(name)
	wantErr(t, "look up the program", err, nil)
	wantEqual(t, "program", found, filepath.Join(added, name))
	w.sys.Host.NewFolders = nil
	wantErr(t, "with the real computer", w.extendPath(), nil)
}
