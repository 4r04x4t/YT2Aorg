package main

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// smallProgram returns a static program for the processor, which does nothing.
func smallProgram(machine elf.Machine, segments ...elf.ProgType) []byte {
	var out bytes.Buffer
	header := elf.Header64{
		Ident: [elf.EI_NIDENT]byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)},
		Type:  uint16(elf.ET_EXEC), Machine: uint16(machine), Version: 1, Phoff: 64, Ehsize: 64, Phentsize: 56,
		Phnum: uint16(len(segments)), Shentsize: 64, // #nosec G115 -- a handful
	}
	write(&out, header)
	for _, kind := range segments {
		write(&out, elf.Prog64{Type: uint32(kind)}) // #nosec G115 -- a constant
	}
	return out.Bytes()
}

func folderFrom(t *testing.T, program []byte) (string, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "program")
	if err := os.WriteFile(file, program, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "colab-build")
	return dir, buildFolder(dir, file)
}

func TestBuildFolderFitsTogether(t *testing.T) {
	program := smallProgram(elf.EM_X86_64, elf.PT_LOAD)
	dir, err := folderFrom(t, program)
	if err != nil {
		t.Fatal(err)
	}
	files := readFolder(t, dir)
	names := slices.Sorted(maps.Keys(files))
	want := []string{"README.hu.md", "README.md", "YT2Aorg.hu.ipynb", "YT2Aorg.ipynb", "yt2aorg-linux-amd64", "yt2aorg-linux-amd64.sha256"}
	if !slices.Equal(names, want) {
		t.Errorf("the folder has %v, want %v", names, want)
	}
	sum := sha256.Sum256(program)
	checksum := hex.EncodeToString(sum[:])
	if got := files["yt2aorg-linux-amd64.sha256"]; got != checksum+"  yt2aorg-linux-amd64\n" {
		t.Errorf("checksum file = %q", got)
	}
	if files["yt2aorg-linux-amd64"] != string(program) {
		t.Error("the program was changed")
	}
	for _, name := range []string{"YT2Aorg.ipynb", "YT2Aorg.hu.ipynb"} {
		source := installStep(t, files[name])
		for _, line := range []string{`version = "my file"  # @param`, `program_checksum = "` + checksum + `"  # @param`} {
			if !strings.Contains(source, "\n"+line) {
				t.Errorf("%s lacks %s", name, line)
			}
		}
	}
	for _, name := range []string{"README.md", "README.hu.md"} {
		if text := files[name]; !strings.Contains(text, checksum) || strings.Contains(text, "[[") {
			t.Errorf("%s has no checksum or an unfilled text:\n%s", name, text)
		}
	}
	// The same folder again is an update.
	if err := buildFolder(dir, filepath.Join(dir, programFile)); err != nil {
		t.Errorf("a second build: %v", err)
	}
}

func readFolder(t *testing.T, dir string) map[string]string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, path := range paths {
		content, err := os.ReadFile(path) // #nosec G304 -- a file of this test
		if err != nil {
			t.Fatal(err)
		}
		files[filepath.Base(path)] = string(content)
	}
	return files
}

func installStep(t *testing.T, content string) string {
	t.Helper()
	var book notebook
	if err := json.Unmarshal([]byte(content), &book); err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(book.Cells, func(c cell) bool { return c.ID == "install" })
	return strings.Join(book.Cells[at].Source, "")
}

// Colab runs programs for Linux on Intel and AMD, and has not every library.
func TestBuildRefusesWhatColabCannotRun(t *testing.T) {
	for name, program := range map[string][]byte{
		"text":            []byte("<html>not found</html>"),
		"ARM":             smallProgram(elf.EM_AARCH64, elf.PT_LOAD),
		"needs libraries": smallProgram(elf.EM_X86_64, elf.PT_INTERP, elf.PT_LOAD),
	} {
		if dir, err := folderFrom(t, program); err == nil {
			t.Errorf("%s: a folder was made", name)
		} else if _, err := os.Stat(dir); err == nil {
			t.Errorf("%s: a part of a folder is there", name)
		}
	}
}

// A folder that somebody uses for something else stays as it is.
func TestBuildLeavesOtherFoldersAlone(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mine.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "program")
	if err := os.WriteFile(file, smallProgram(elf.EM_X86_64, elf.PT_LOAD), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := buildFolder(dir, file); err == nil || !strings.Contains(err.Error(), "mine.txt") {
		t.Errorf("err = %v", err)
	}
}

func TestBuildVersion(t *testing.T) {
	for _, tt := range []struct{ commit, changes, want string }{
		{"0123456789abcdef", "", "colab-0123456"},
		{"0123456789abcdef", " M go.mod\n", "colab-0123456-changed"},
	} {
		if got := buildVersion(tt.commit, tt.changes); got != tt.want {
			t.Errorf("buildVersion(%q, %q) = %q, want %q", tt.commit, tt.changes, got, tt.want)
		}
	}
}

func write(out *bytes.Buffer, value any) { _ = binary.Write(out, binary.LittleEndian, value) }
