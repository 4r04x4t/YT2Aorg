package wire

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// writeS3Keys stores access and secret in the [s3] section of the ini file at
// path, keeping every other section and key. The file and its directory are
// created with owner-only permissions; the write is atomic.
func writeS3Keys(path, access, secret string) error {
	old, err := os.ReadFile(path) // #nosec G304 -- the user's own ia.ini
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	content := setS3Keys(string(old), access, secret)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".ia-*.ini")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// setS3Keys returns ini with access and secret set in its [s3] section.
func setS3Keys(ini, access, secret string) string {
	e := &s3Editor{access: access, secret: secret}
	sc := bufio.NewScanner(strings.NewReader(ini))
	for sc.Scan() {
		e.line(sc.Text())
	}
	if e.inS3 {
		e.flush()
	}
	if !e.sawS3 {
		if n := len(e.out); n > 0 && strings.TrimSpace(e.out[n-1]) != "" {
			e.out = append(e.out, "")
		}
		e.out = append(e.out, "[s3]")
		e.flush()
	}
	return strings.Join(e.out, "\n") + "\n"
}

// s3Editor rewrites an ini file line by line.
type s3Editor struct {
	access, secret                        string
	out                                   []string
	inS3, sawS3, wroteAccess, wroteSecret bool
}

// line handles one input line.
func (e *s3Editor) line(line string) {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "[") {
		if e.inS3 {
			e.flush()
		}
		e.inS3 = strings.EqualFold(strings.Trim(trimmed, "[] "), "s3")
		e.sawS3 = e.sawS3 || e.inS3
		e.out = append(e.out, line)
		return
	}
	key, _, isPair := strings.Cut(trimmed, "=")
	switch k := strings.ToLower(strings.TrimSpace(key)); {
	case e.inS3 && isPair && k == "access":
		e.out = append(e.out, "access = "+e.access)
		e.wroteAccess = true
	case e.inS3 && isPair && k == "secret":
		e.out = append(e.out, "secret = "+e.secret)
		e.wroteSecret = true
	default:
		e.out = append(e.out, line)
	}
}

// flush writes the keys not yet written into the current [s3] section.
func (e *s3Editor) flush() {
	if !e.wroteAccess {
		e.out = append(e.out, "access = "+e.access)
	}
	if !e.wroteSecret {
		e.out = append(e.out, "secret = "+e.secret)
	}
	e.wroteAccess, e.wroteSecret = true, true
}
