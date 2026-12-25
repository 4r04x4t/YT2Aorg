package main

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// A build folder holds everything that Google Colab needs before there is a release:
// the program, its checksum, and notebooks that take exactly this program from a file.

const (
	programFile  = "yt2aorg-linux-amd64"
	checksumFile = programFile + ".sha256"
	infoPackage  = "github.com/4r04x4t/YT2Aorg/internal/buildinfo"
)

// buildFolder makes the folder dir. It takes ready as the program, or builds one from
// this source tree when ready is "". Nothing is written before all of it is right.
func buildFolder(dir, ready string) error {
	program, err := programFor(ready)
	if err != nil {
		return err
	}
	if err := runsOnColab(program); err != nil {
		return err
	}
	sum := sha256.Sum256(program)
	checksum := hex.EncodeToString(sum[:])
	files, err := notebooks(installed{version: "my file", checksum: checksum})
	if err != nil {
		return err
	}
	if err := addGuides(files, checksum); err != nil {
		return err
	}
	files[programFile] = program
	files[checksumFile] = []byte(checksum + "  " + programFile + "\n")
	if err := onlyThese(dir, files); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { // #nosec G301 -- published files
		return err
	}
	if err := writeFiles(dir, files); err != nil {
		return err
	}
	fmt.Printf("%s is ready. SHA-256 of the program: %s\n", dir, checksum)
	return nil
}

// onlyThese fails when dir holds anything else than an older build.
func onlyThese(dir string, files map[string][]byte) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, entry := range entries {
		if files[entry.Name()] == nil {
			return fmt.Errorf("%s holds %s, which is no part of a build. Choose an empty folder", dir, entry.Name())
		}
	}
	return err
}

func programFor(ready string) ([]byte, error) {
	if ready != "" {
		return os.ReadFile(ready) // #nosec G304 -- named by the person who runs this
	}
	dir, err := os.MkdirTemp("", "yt2aorg-colab-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	target := filepath.Join(dir, programFile)
	if err := compile(target); err != nil {
		return nil, err
	}
	return os.ReadFile(target) // #nosec G304 -- written above
}

// compile builds the program like a release, see .goreleaser.yaml.
func compile(target string) error {
	commit, err := output("git", "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	date, err := output("git", "log", "-1", "--format=%cI")
	if err != nil {
		return err
	}
	changes, err := output("git", "status", "--porcelain")
	if err != nil {
		return err
	}
	flags := fmt.Sprintf("-s -w -X %[1]s.version=%[2]s -X %[1]s.commit=%.7[3]s -X %[1]s.date=%[4]s",
		infoPackage, buildVersion(commit, changes), commit, date)
	build := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags", flags, "-o", target, "github.com/4r04x4t/YT2Aorg/cmd/yt2aorg") // #nosec G204 -- fixed command
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOAMD64=v1")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	return build.Run()
}

// buildVersion names the build. A source tree with changes has no name of its own.
func buildVersion(commit, changes string) string {
	version := fmt.Sprintf("colab-%.7s", commit)
	if strings.TrimSpace(changes) != "" {
		version += "-changed"
	}
	return version
}

func output(name string, arguments ...string) (string, error) {
	out, err := exec.Command(name, arguments...).Output() // #nosec G204 -- fixed commands
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", name, strings.Join(arguments, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// runsOnColab fails unless program is one for 64-bit Linux on Intel or AMD that needs no
// libraries.
func runsOnColab(program []byte) error {
	file, err := elf.NewFile(bytes.NewReader(program))
	if err != nil {
		return fmt.Errorf("this is no program for Linux: %w", err)
	}
	if file.Machine != elf.EM_X86_64 {
		return fmt.Errorf("the program is for %s, and Google Colab needs %s", file.Machine, elf.EM_X86_64)
	}
	if slices.ContainsFunc(file.Progs, func(p *elf.Prog) bool { return p.Type == elf.PT_INTERP }) {
		return errors.New("the program needs libraries of the system; build it with CGO_ENABLED=0")
	}
	return nil
}

// addGuides adds the short descriptions of the folder.
func addGuides(files map[string][]byte, checksum string) error {
	guides, err := fs.Glob(sources, "guide/*.md")
	if err != nil {
		return err
	}
	for _, name := range guides {
		text, err := sources.ReadFile(name)
		if err != nil {
			return err
		}
		language := strings.TrimSuffix(path.Base(name), ".md")
		target := "README." + language + ".md"
		if language == "en" {
			target = "README.md"
		}
		files[target] = bytes.ReplaceAll(text, []byte("[[checksum]]"), []byte(checksum))
	}
	return nil
}
