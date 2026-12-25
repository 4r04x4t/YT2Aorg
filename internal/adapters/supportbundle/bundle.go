package supportbundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"
)

// Folder is the folder inside the bundle.
const Folder = "yt2aorg-support"

// Part is one file of a bundle. Its text has been cleaned.
type Part struct {
	Name string
	Text string
}

// maxPart limits what is kept of one part. The end of a log says the most.
const maxPart = 8 << 20

// ErrLeak reports a finished bundle that still held something private.
var ErrLeak = errors.New("the finished bundle still held something private, so it was thrown away")

// Pack returns the finished bundle as a tar.gz. It reads the file back and searches it:
// what counts is what would be sent, not what was meant to be written.
func Pack(parts []Part, scrubber *Scrubber, now time.Time) ([]byte, error) {
	var out bytes.Buffer
	compressed := gzip.NewWriter(&out)
	archive := tar.NewWriter(compressed)
	for _, part := range parts {
		header := &tar.Header{
			Typeflag: tar.TypeReg, Name: path.Join(Folder, part.Name), Mode: 0o600, Size: int64(len(part.Text)), ModTime: now.Truncate(time.Second),
		}
		if err := archive.WriteHeader(header); err != nil {
			return nil, fmt.Errorf("pack %s: %w", part.Name, err)
		}
		if _, err := io.WriteString(archive, part.Text); err != nil {
			return nil, fmt.Errorf("pack %s: %w", part.Name, err)
		}
	}
	if err := errors.Join(archive.Close(), compressed.Close()); err != nil {
		return nil, fmt.Errorf("pack the bundle: %w", err)
	}
	if err := check(out.Bytes(), scrubber); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func check(bundle []byte, scrubber *Scrubber) error {
	compressed, err := gzip.NewReader(bytes.NewReader(bundle))
	if err != nil {
		return fmt.Errorf("read the bundle back: %w", err)
	}
	for archive := tar.NewReader(compressed); ; {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the bundle back: %w", err)
		}
		content, err := io.ReadAll(archive)
		if err != nil {
			return fmt.Errorf("read the bundle back: %w", err)
		}
		if found := scrubber.Leak(string(content)); found != "" {
			return fmt.Errorf("%w: %s, in %s", ErrLeak, found, path.Base(header.Name))
		}
	}
}

// ReadParts reads the parts that the installer collected as an administrator, from a tar
// file. Only the wanted names are read, and only plain files.
func ReadParts(in io.Reader, wanted ...string) (map[string]string, error) {
	parts := map[string]string{}
	for archive := tar.NewReader(in); ; {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return parts, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read what the installer collected: %w", err)
		}
		name := strings.TrimPrefix(path.Clean(header.Name), "./")
		if header.Typeflag != tar.TypeReg || !slices.Contains(wanted, name) {
			continue
		}
		text, err := tail(archive, header.Size)
		if err != nil {
			return nil, fmt.Errorf("read what the installer collected: %s: %w", name, err)
		}
		parts[name] = text
	}
}

// tail returns the last part of a text, beginning with a whole line.
func tail(in io.Reader, size int64) (string, error) {
	if size <= maxPart {
		content, err := io.ReadAll(in)
		return strings.ToValidUTF8(string(content), "?"), err
	}
	if _, err := io.CopyN(io.Discard, in, size-maxPart); err != nil {
		return "", err
	}
	content, err := io.ReadAll(in)
	_, rest, _ := strings.Cut(string(content), "\n")
	return "(the beginning was cut off)\n" + strings.ToValidUTF8(rest, "?"), err
}
