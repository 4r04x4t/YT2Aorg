package iarchive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ErrNotVerified reports that archive.org did not list every uploaded file
// with the expected size and checksum before the verify timeout.
var ErrNotVerified = errors.New("internet archive does not list every uploaded file")

// Verify asks every 30 s at first and waits up to six hours in all: while
// archive.org is overloaded it lists even a complete upload hours late.
// After half an hour of waiting the answer is unlikely to come soon, and
// Verify asks five times less often.
const (
	defaultPollInterval  = 30 * time.Second
	defaultVerifyTimeout = 6 * time.Hour
	verifySlowAfter      = 30 * time.Minute
	verifySlowFactor     = 5
)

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
// naming the files still missing. A bad answer in between, such as an error
// page, only means "ask again later"; the last one is part of the final
// error. Failures that asking again cannot change end the polling at once.
//
// The waits between the polls add up to the verify timeout at most, so the
// polling ends even when the clock does not move, as in tests.
func (c *Client) Verify(ctx context.Context, item domain.Item) error {
	want, err := expectedItem(ctx, item)
	if err != nil {
		return fmt.Errorf("verify %s: %w", item.Identifier, err)
	}
	ctx, cancel := context.WithTimeout(ctx, c.verifyTimeout)
	defer cancel()
	missing := []string{"item not listed yet"}
	var lastErr error
	var waited time.Duration
	for {
		md, _, err := c.metadata(ctx, item.Identifier)
		switch {
		case err == nil:
			lastErr = nil
			missing = compareFiles(want, md.Files)
			if len(missing) == 0 {
				return nil
			}
		case ctx.Err() != nil:
			return notVerified(item.Identifier, missing, ctx.Err(), lastErr)
		case errors.Is(err, errAnswerTooLarge) || !retryableTransport(err):
			return fmt.Errorf("verify %s: %w", item.Identifier, err)
		default:
			lastErr = err
		}
		wait := c.pollWait(waited)
		if wait <= 0 {
			return notVerified(item.Identifier, missing, context.DeadlineExceeded, lastErr)
		}
		if err := c.sleep(ctx, wait); err != nil {
			return notVerified(item.Identifier, missing, err, lastErr)
		}
		waited += wait
	}
}

// pollWait returns the wait before the next poll of Verify, after waited in
// earlier waits: the poll interval, five times as long once verifySlowAfter
// has passed, and never beyond the verify timeout. It is 0 when the timeout
// is used up. The waits are summed instead of reading the clock, so that the
// result does not depend on how long the polls take.
func (c *Client) pollWait(waited time.Duration) time.Duration {
	interval := c.pollInterval
	if waited >= verifySlowAfter {
		interval *= verifySlowFactor
	}
	return min(interval, c.verifyTimeout-waited)
}

// Present implements ports.Archive with one Metadata API request.
func (c *Client) Present(ctx context.Context, item domain.Item) (bool, error) {
	want, err := expectedItem(ctx, item)
	if err != nil {
		return false, fmt.Errorf("check files of %s: %w", item.Identifier, err)
	}
	remote, err := c.remoteFiles(ctx, item.Identifier)
	if err != nil {
		return false, fmt.Errorf("check files of %s: %w", item.Identifier, err)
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

// remoteFiles returns the item's current file list by name; it is empty when
// there is no such item.
func (c *Client) remoteFiles(ctx context.Context, identifier string) (map[string][]iaFile, error) {
	md, _, err := c.metadata(ctx, identifier)
	if err != nil {
		return nil, err
	}
	remote := make(map[string][]iaFile, len(md.Files))
	for _, f := range md.Files {
		remote[f.Name] = append(remote[f.Name], f)
	}
	return remote, nil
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

// notVerified describes why polling ended. answer is the last failed answer,
// or nil when the last one could be read. Its text is quoted and not wrapped: a
// busy answer to the last look does not make this domain.ErrArchiveBusy, after
// which the job would send the upload again.
func notVerified(id string, missing []string, cause, answer error) error {
	err := fmt.Errorf("verify %s: %w: %s: %w", id, ErrNotVerified, strings.Join(missing, ", "), cause)
	if answer != nil {
		err = fmt.Errorf("%w (last answer: %v)", err, answer)
	}
	return err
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
