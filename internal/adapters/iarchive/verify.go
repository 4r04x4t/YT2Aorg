package iarchive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ErrNotVerified reports that archive.org did not list every uploaded file
// with the expected size and checksum before the verify timeout.
var ErrNotVerified = errors.New("internet archive does not list every uploaded file")

// expectedFile is what Verify looks for in the item's file list.
type expectedFile struct {
	name string
	size int64
	md5  string // "" when the local file is gone
}

// Verify polls the Metadata API until every file of item is listed with its
// size and, when archive.org has computed it, the same MD5 as the local file.
// It gives up when ctx ends or the verify timeout (WithVerifyPolling)
// passes, returning an error that wraps ErrNotVerified and names the files
// still missing.
func (c *Client) Verify(ctx context.Context, item domain.Item) error {
	if item.Identifier == "" {
		return errors.New("verify: empty identifier")
	}
	want := expectedFiles(item.Files)
	ctx, cancel := context.WithTimeout(ctx, c.verifyTimeout)
	defer cancel()
	missing := []string{"item not listed yet"}
	for {
		md, _, err := c.metadata(ctx, item.Identifier)
		if err != nil {
			if ctx.Err() != nil {
				return notVerified(item.Identifier, missing, ctx.Err())
			}
			return fmt.Errorf("verify %s: %w", item.Identifier, err)
		}
		missing = compareFiles(want, md.Files)
		if len(missing) == 0 {
			return nil
		}
		if err := c.sleep(ctx, c.pollInterval); err != nil {
			return notVerified(item.Identifier, missing, err)
		}
	}
}

func notVerified(id string, missing []string, cause error) error {
	return fmt.Errorf("verify %s: %w: %s: %w", id, ErrNotVerified, strings.Join(missing, ", "), cause)
}

// expectedFiles reads sizes and checksums of the local files; when a file is
// no longer on disk, its recorded size is used and the checksum skipped.
func expectedFiles(files []domain.File) []expectedFile {
	out := make([]expectedFile, 0, len(files))
	for _, f := range files {
		e := expectedFile{name: f.Name, size: f.Size, md5: f.MD5}
		if e.md5 != "" {
			out = append(out, e)
			continue
		}
		if fh, err := os.Open(f.Path); err == nil {
			if st, err := fh.Stat(); err == nil && st.Mode().IsRegular() {
				e.size = st.Size()
				e.md5, _ = fileMD5(fh, e.size)
			}
			_ = fh.Close()
		}
		out = append(out, e)
	}
	return out
}

// compareFiles returns a description of every expected file that the remote
// list lacks or holds with a different size or MD5.
func compareFiles(want []expectedFile, remote []iaFile) []string {
	byName := make(map[string]iaFile, len(remote))
	for _, f := range remote {
		byName[f.Name] = f
	}
	var missing []string
	for _, w := range want {
		r, ok := byName[w.name]
		switch {
		case !ok:
			missing = append(missing, w.name+" (not listed)")
		case int64(r.Size) != w.size:
			missing = append(missing, fmt.Sprintf("%s (size %d, want %d)", w.name, r.Size, w.size))
		case r.MD5 != "" && w.md5 != "" && !strings.EqualFold(r.MD5, w.md5):
			missing = append(missing, w.name+" (md5 differs)")
		}
	}
	return missing
}
