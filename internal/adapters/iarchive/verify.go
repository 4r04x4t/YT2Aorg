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
	md5  string
}

// Verify polls the Metadata API until every file of item is listed with its
// size and, when archive.org has computed it, the same MD5 as the local file.
// Every local file must remain readable and regular while it is hashed.
// Local hashing follows ctx. Remote polling gives up when ctx ends or the
// verify timeout (WithVerifyPolling) passes, wrapping ErrNotVerified and
// naming the files still missing.
func (c *Client) Verify(ctx context.Context, item domain.Item) error {
	want, err := expectedItem(ctx, item)
	if err != nil {
		return fmt.Errorf("verify %s: %w", item.Identifier, err)
	}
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

// Present implements ports.Archive with one Metadata API request.
func (c *Client) Present(ctx context.Context, item domain.Item) (bool, error) {
	want, err := expectedItem(ctx, item)
	if err != nil {
		return false, fmt.Errorf("check files of %s: %w", item.Identifier, err)
	}
	md, _, err := c.metadata(ctx, item.Identifier)
	if err != nil {
		return false, fmt.Errorf("check files of %s: %w", item.Identifier, err)
	}
	remote := make(map[string][]iaFile, len(md.Files))
	for _, f := range md.Files {
		remote[f.Name] = append(remote[f.Name], f)
	}
	present := true
	for _, w := range want {
		listed, err := sameContent(w, remote[w.name])
		if err != nil {
			return false, fmt.Errorf("check files of %s: %q: %w", item.Identifier, w.name, err)
		}
		present = present && listed
	}
	return present, nil
}

// sameContent compares a local file with every remote entry of its name.
func sameContent(want expectedFile, remote []iaFile) (listed bool, err error) {
	for _, r := range remote {
		switch {
		case r.Size.known && r.Size.value != want.size,
			r.MD5 != "" && !strings.EqualFold(r.MD5, want.md5):
			return false, domain.ErrRemoteFileDiffers
		case !r.Size.known || r.MD5 == "":
			return false, fmt.Errorf("%w: size or checksum not available yet", ErrNotVerified)
		}
	}
	return len(remote) > 0, nil
}

// expectedItem checks that item can be compared with the archive and reads
// sizes and checksums of its local files.
func expectedItem(ctx context.Context, item domain.Item) ([]expectedFile, error) {
	if item.Identifier == "" {
		return nil, errors.New("empty identifier")
	}
	if len(item.Files) == 0 {
		return nil, errors.New("no files")
	}
	if err := rejectDuplicateFileNames(item.Files); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return expectedFiles(ctx, item.Files)
}

func notVerified(id string, missing []string, cause error) error {
	return fmt.Errorf("verify %s: %w: %s: %w", id, ErrNotVerified, strings.Join(missing, ", "), cause)
}

// expectedFiles reads sizes and checksums of the local files.
func expectedFiles(ctx context.Context, files []domain.File) ([]expectedFile, error) {
	out := make([]expectedFile, 0, len(files))
	for _, f := range files {
		e, err := expectedLocalFile(ctx, f)
		if err != nil {
			return nil, fmt.Errorf("read local file %q: %w", f.Name, err)
		}
		out = append(out, e)
	}
	return out, nil
}

func expectedLocalFile(ctx context.Context, f domain.File) (result expectedFile, err error) {
	if err := ctx.Err(); err != nil {
		return result, err
	}
	st, err := os.Stat(f.Path)
	if err != nil {
		return result, err
	}
	if !st.Mode().IsRegular() {
		return result, errors.New("not a regular file")
	}
	fh, err := os.Open(f.Path)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, fh.Close()) }()
	st, err = fh.Stat()
	if err != nil {
		return result, err
	}
	if !st.Mode().IsRegular() {
		return result, errors.New("not a regular file")
	}
	sum, err := fileMD5(ctx, fh, st.Size())
	if err != nil {
		return result, err
	}
	return expectedFile{name: f.Name, size: st.Size(), md5: sum}, nil
}

// compareFiles returns a description of every expected file that the remote
// list lacks or holds with a different size or MD5.
func compareFiles(want []expectedFile, remote []iaFile) []string {
	byName := make(map[string]iaFile, len(remote))
	duplicates := make(map[string]bool)
	for _, f := range remote {
		if _, exists := byName[f.Name]; exists {
			duplicates[f.Name] = true
		}
		byName[f.Name] = f
	}
	var missing []string
	for _, w := range want {
		r, ok := byName[w.name]
		switch {
		case !ok:
			missing = append(missing, w.name+" (not listed)")
		case duplicates[w.name]:
			missing = append(missing, w.name+" (listed more than once)")
		case !r.Size.known:
			missing = append(missing, w.name+" (size unavailable)")
		case r.Size.value != w.size:
			missing = append(missing, fmt.Sprintf("%s (size %d, want %d)", w.name, r.Size.value, w.size))
		case r.MD5 != "" && w.md5 != "" && !strings.EqualFold(r.MD5, w.md5):
			missing = append(missing, w.name+" (md5 differs)")
		}
	}
	return missing
}
