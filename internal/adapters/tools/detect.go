package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Tool describes an installed tool.
type Tool struct {
	// Name is YtDlp, Deno or FFmpeg.
	Name string
	// Path is the executable's path.
	Path string
	// Version is the version number, e.g. "2026.12.06", "2.9.8" or "n9.1".
	Version string
	// VersionLine is the first line the version command printed.
	VersionLine string
	// Managed is true when the tool lives in the data directory's bin.
	Managed bool
}

// versionArgs maps each tool to the arguments that print its version.
func versionArgs(name string) ([]string, bool) {
	switch name {
	case YtDlp, Deno:
		return []string{"--version"}, true
	case FFmpeg:
		return []string{"-version"}, true
	}
	return nil, false
}

// Detect finds a tool in <data>/bin, then on the PATH, and runs it to read
// its version.
func (m *Manager) Detect(ctx context.Context, name string) (Tool, error) {
	args, ok := versionArgs(name)
	if !ok {
		return Tool{}, fmt.Errorf("tools: %w: %q", ErrUnknownTool, name)
	}
	path, managed, err := m.find(name)
	if err != nil {
		return Tool{}, err
	}
	out, err := m.run(ctx, path, args...)
	if err != nil {
		return Tool{}, fmt.Errorf("tools: %s %s: %w", path, args[0], err)
	}
	version, line := parseVersion(name, string(out))
	if line == "" {
		return Tool{}, fmt.Errorf("tools: %s: %w", path, ErrNoVersion)
	}
	return Tool{Name: name, Path: path, Version: version, VersionLine: line, Managed: managed}, nil
}

// find returns the tool's path and whether it is the managed copy.
func (m *Manager) find(name string) (string, bool, error) {
	managed := filepath.Join(m.BinDir(), exeName(name, goosRuntime()))
	if st, err := os.Stat(managed); err == nil && st.Mode().IsRegular() {
		return managed, true, nil
	}
	path, err := m.lookPath(name)
	if err != nil {
		return "", false, fmt.Errorf("tools: %s: %w (not in %s or on the PATH)", name, ErrNotFound, m.BinDir())
	}
	return path, false, nil
}

// parseVersion returns the version number and the first non-empty line of a
// version command's output.
func parseVersion(name, out string) (version, line string) {
	for l := range strings.Lines(out) {
		if line = strings.TrimSpace(l); line != "" {
			break
		}
	}
	fields := strings.Fields(line)
	switch {
	case name == Deno && len(fields) >= 2 && fields[0] == "deno":
		return fields[1], line
	case name == FFmpeg && len(fields) >= 3 && fields[0] == "ffmpeg" && fields[1] == "version":
		return fields[2], line
	}
	return line, line
}
