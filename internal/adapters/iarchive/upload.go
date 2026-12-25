package iarchive

import (
	"context"
	"crypto/md5" // #nosec G501 -- IA-S3 verifies uploads with MD5 checksums
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// localFile is an open file of the item, ready to be streamed.
type localFile struct {
	domain.File
	f    *os.File
	size int64
	// md5 is the checksum when it is already known, else "".
	md5 string
}

// Upload creates the item and uploads its files in order through IA-S3, one
// PUT per file. The first request creates the bucket and carries the item
// metadata and the total size; derivation is queued only after the last
// file. Bodies are streamed from disk with a known Content-Length and
// Content-MD5. Failed requests are retried per the RetryPolicy. When the
// archive turned down the first file, the error is domain.ErrNothingUploaded.
func (c *Client) Upload(ctx context.Context, item domain.Item) error {
	return c.upload(ctx, item, uploadHooks{})
}

// UploadWithRetryCharge charges retries and any growth beyond the file sizes
// already charged by the caller before sending those bytes.
func (c *Client) UploadWithRetryCharge(
	ctx context.Context, item domain.Item, charge func(context.Context, int64) error,
) error {
	if charge == nil {
		return errors.New("upload: missing retry charge function")
	}
	return c.upload(ctx, item, uploadHooks{charge: charge})
}

// UploadAnnounced is Upload for a caller that keeps a journal. It calls
// announce with the name and content of every file right before the first
// request that sends it. When announce fails, neither that file nor a later one
// is sent. The next call, and a nil result, mean that the archive confirmed the
// file before. Unless create is set, the item exists already and its metadata is not
// sent. charge works as in UploadWithRetryCharge; nil means no data cap.
func (c *Client) UploadAnnounced(
	ctx context.Context, item domain.Item, create bool,
	announce func(context.Context, domain.SentFile) error, charge func(context.Context, int64) error,
) error {
	if announce == nil {
		return errors.New("upload: missing announce function")
	}
	return c.upload(ctx, item, uploadHooks{existing: !create, announce: announce, charge: charge})
}

// uploadHooks adapt an upload to its caller; the zero value creates an item and
// tells nobody.
type uploadHooks struct {
	existing bool
	announce func(context.Context, domain.SentFile) error
	charge   func(context.Context, int64) error
}

// ready prepares the next file and tells the caller about it.
func (h uploadHooks) ready(ctx context.Context, lf *localFile) error {
	if err := chargeGrowth(ctx, *lf, h.charge); err != nil {
		return err
	}
	if h.announce == nil {
		return nil
	}
	sum, err := fileMD5(ctx, lf.f, lf.size)
	if err != nil {
		return fmt.Errorf("upload %s: %w", lf.Name, err)
	}
	lf.md5 = sum
	if err := h.announce(ctx, domain.SentFile{Name: lf.Name, Size: lf.size, MD5: sum}); err != nil {
		return fmt.Errorf("announce upload of %s: %w", lf.Name, err)
	}
	return nil
}

func (c *Client) upload(ctx context.Context, item domain.Item, hooks uploadHooks) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.checkUpload(item); err != nil {
		return err
	}
	files, err := openFiles(ctx, item.Files)
	defer func() {
		for _, lf := range files {
			_ = lf.f.Close()
		}
	}()
	if err != nil {
		return err
	}
	var total int64
	for _, lf := range files {
		total += lf.size
	}
	for i, lf := range files {
		if err := hooks.ready(ctx, &lf); err != nil {
			if i == 0 {
				err = fmt.Errorf("%w: %w", domain.ErrNothingUploaded, err)
			}
			return err
		}
		h := http.Header{}
		if i == 0 && !hooks.existing {
			h = metadataHeaders(item.Metadata)
			h.Set("x-amz-auto-make-bucket", "1")
			h.Set("x-archive-size-hint", strconv.FormatInt(total, 10))
		}
		if i < len(files)-1 {
			h.Set("x-archive-queue-derive", "0")
		}
		if err := c.putFile(ctx, item.Identifier, lf, h, hooks.charge); err != nil {
			var refused *refusedError
			if i == 0 && errors.As(err, &refused) {
				return fmt.Errorf("%w: %w", domain.ErrNothingUploaded, err)
			}
			return err
		}
	}
	return nil
}

// chargeGrowth charges what a file has grown beyond the size already charged.
func chargeGrowth(ctx context.Context, lf localFile, charge func(context.Context, int64) error) error {
	if charge == nil {
		return nil
	}
	if lf.Size < 0 {
		return fmt.Errorf("upload %s: negative accounted size", lf.Name)
	}
	if lf.size > lf.Size {
		if err := charge(ctx, lf.size-lf.Size); err != nil {
			return fmt.Errorf("charge upload %s: %w", lf.Name, err)
		}
	}
	return nil
}

// Append uploads files into an existing item without sending item metadata or
// create/size-hint headers. File names must be unique and the item identifier
// must remain unchanged.
//
// It never replaces a file: before the first byte is sent it compares every
// file with the item's listing. A file that is already there with the same
// content is not sent again; one with other content is
// domain.ErrRemoteFileDiffers, and then nothing is uploaded.
func (c *Client) Append(ctx context.Context, item domain.Item) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.checkUpload(item); err != nil {
		return err
	}
	files, err := openFiles(ctx, item.Files)
	defer func() {
		for _, file := range files {
			_ = file.f.Close()
		}
	}()
	if err != nil {
		return err
	}
	missing, err := c.missingFiles(ctx, item.Identifier, files)
	if err != nil {
		return err
	}
	for index, file := range missing {
		header := http.Header{}
		if index < len(missing)-1 {
			header.Set("x-archive-queue-derive", "0")
		}
		if err := c.putFile(ctx, item.Identifier, file, header, nil); err != nil {
			return err
		}
	}
	return nil
}

// missingFiles returns the files that the item does not list yet, with their
// checksums. It fails when a listed file has other content or cannot be
// compared yet.
func (c *Client) missingFiles(ctx context.Context, identifier string, files []localFile) ([]localFile, error) {
	files = slices.Clone(files)
	for i, file := range files {
		sum, err := fileMD5(ctx, file.f, file.size)
		if err != nil {
			return nil, fmt.Errorf("append %s: %w", file.Name, err)
		}
		files[i].md5 = sum
	}
	remote, err := c.remoteFiles(ctx, identifier)
	if err != nil {
		return nil, fmt.Errorf("append to %s: %w", identifier, err)
	}
	var missing []localFile
	for _, file := range files {
		want := expectedFile{name: file.Name, size: file.size, md5: file.md5}
		listed, err := sameContent(want, remote[file.Name])
		if err != nil {
			return nil, fmt.Errorf("append %s/%s: %w", identifier, file.Name, err)
		}
		if !listed {
			missing = append(missing, file)
		}
	}
	return missing, nil
}

func (c *Client) checkUpload(item domain.Item) error {
	if creds := c.keys.get(); creds.AccessKey == "" || creds.SecretKey == "" {
		return ErrNoCredentials
	}
	if item.Identifier == "" || item.Identifier == "." || item.Identifier == ".." ||
		strings.ContainsAny(item.Identifier, "/\\") {
		return fmt.Errorf("upload: invalid identifier %q", item.Identifier)
	}
	if len(item.Files) == 0 {
		return fmt.Errorf("upload %s: no files", item.Identifier)
	}
	if err := rejectDuplicateFileNames(item.Files); err != nil {
		return fmt.Errorf("upload %s: %w", item.Identifier, err)
	}
	for key := range item.Metadata {
		if !validMetaKey(key) {
			return fmt.Errorf("upload %s: invalid metadata key %q", item.Identifier, key)
		}
	}
	for _, f := range item.Files {
		if slices.ContainsFunc(strings.Split(f.Name, "/"), func(segment string) bool {
			return segment == "" || segment == "." || segment == ".."
		}) {
			return fmt.Errorf("upload %s: invalid file name %q", item.Identifier, f.Name)
		}
	}
	return nil
}

func rejectDuplicateFileNames(files []domain.File) error {
	seen := make(map[string]bool, len(files))
	for _, file := range files {
		if seen[file.Name] {
			return fmt.Errorf("duplicate file name %q", file.Name)
		}
		seen[file.Name] = true
	}
	return nil
}

// openFiles opens every file and reads its size. On error the files opened
// so far are returned so the caller can close them.
func openFiles(ctx context.Context, files []domain.File) ([]localFile, error) {
	out := make([]localFile, 0, len(files))
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		f, err := os.Open(file.Path)
		if err != nil {
			return out, fmt.Errorf("upload %s: %w", file.Name, err)
		}
		out = append(out, localFile{File: file, f: f})
		st, err := f.Stat()
		if err != nil {
			return out, fmt.Errorf("upload %s: %w", file.Name, err)
		}
		if !st.Mode().IsRegular() {
			return out, fmt.Errorf("upload %s: %s is not a regular file", file.Name, file.Path)
		}
		out[len(out)-1].size = st.Size()
	}
	return out, nil
}

// fileMD5 streams the file through MD5 and returns the hex digest.
func fileMD5(ctx context.Context, f *os.File, size int64) (string, error) {
	h := md5.New() // #nosec G401 -- checksum required by IA-S3, not used for security
	n, err := io.Copy(h, contextReader{ctx: ctx, reader: io.NewSectionReader(f, 0, size)})
	if err != nil {
		return "", err
	}
	if n != size {
		return "", fmt.Errorf("%w: read %d of %d bytes", io.ErrUnexpectedEOF, n, size)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

// putFile uploads one file. extra holds the per-request IA headers.
func (c *Client) putFile(ctx context.Context, identifier string, lf localFile, extra http.Header, charge func(context.Context, int64) error) error {
	sum := lf.md5
	if sum == "" {
		var err error
		if sum, err = fileMD5(ctx, lf.f, lf.size); err != nil {
			return fmt.Errorf("upload %s: %w", lf.Name, err)
		}
	}
	u := c.s3URL + "/" + quote(identifier, "") + "/" + quote(lf.Name, "/")
	attempt := 0
	resp, err := c.do(ctx, func(ctx context.Context) (*http.Request, error) {
		if attempt > 0 && charge != nil {
			if err := charge(ctx, lf.size); err != nil {
				return nil, fmt.Errorf("charge upload retry %s: %w", lf.Name, err)
			}
		}
		attempt++
		// A fresh reader per attempt: ReadAt is safe even if a previous
		// attempt's transport goroutine is still finishing.
		var body io.Reader = http.NoBody
		if lf.size > 0 {
			ctx, body = c.watchBody(ctx, reportUpload(ctx, lf, c.limitBody(ctx, io.NewSectionReader(lf.f, 0, lf.size))))
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, body)
		if err != nil {
			return nil, err
		}
		req.ContentLength = lf.size
		for k, v := range extra {
			req.Header[k] = v
		}
		c.authorize(req)
		// IA-S3 expects the hex digest, as the internetarchive library sends it.
		req.Header.Set("Content-MD5", sum)
		return req, nil
	})
	if err != nil {
		return fmt.Errorf("upload %s/%s: %w", identifier, lf.Name, err)
	}
	if resp.StatusCode/100 == 2 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return resp.Body.Close()
	}
	if resp.StatusCode/100 == 3 {
		// The client never follows redirects of a PUT (see
		// withRedirectPolicy): that would resend the keys and could turn
		// the PUT into a GET whose 200 looks like success.
		_ = resp.Body.Close()
		err = fmt.Errorf("unexpected redirect (HTTP %d) to %q", resp.StatusCode, c.redact(resp.Header.Get("Location")))
	} else {
		err = refusal(c.readHTTPError(resp))
	}
	if attempt == 1 {
		// Nobody knows what earlier attempts did.
		err = &refusedError{err}
	}
	return fmt.Errorf("upload %s/%s: %w", identifier, lf.Name, err)
}

// metadataHeaders encodes item metadata as IA-S3 headers. A key with one
// value becomes x-archive-meta-<key>; several values become
// x-archive-meta01-<key>, x-archive-meta02-<key>, … Underscores in keys are
// sent as "--", which IA-S3 turns back into "_".
//
// Keys that end up as the same header are one field for the archive. Only the
// first in byte order is sent, whole, so the result never depends on map
// order. Generated keys are lower case, so a key typed as "Title" or
// "external--id" wins over the generated one.
func metadataHeaders(md domain.Metadata) http.Header {
	h := http.Header{}
	sent := make(map[string]bool, len(md))
	for _, key := range slices.Sorted(maps.Keys(md)) {
		values := md[key]
		name := strings.ReplaceAll(strings.ToLower(key), "_", "--")
		if sent[name] {
			continue
		}
		sent[name] = true
		if len(values) == 1 {
			h.Set("x-archive-meta-"+name, metaHeaderValue(values[0]))
			continue
		}
		for i, v := range values {
			h.Set(fmt.Sprintf("x-archive-meta%02d-%s", i+1, name), metaHeaderValue(v))
		}
	}
	return h
}

// validMetaKey reports whether key can be sent in an x-archive-meta-*
// header name: a non-empty ASCII HTTP token (RFC 9110). archive.org keys are
// letters, digits, "-" and "_" in practice.
func validMetaKey(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		if c := key[i]; !isUnreserved(c) && strings.IndexByte("!#$%&'*+^`|", c) < 0 {
			return false
		}
	}
	return true
}

// metaHeaderValue returns v, or IA's uri(<percent-encoded UTF-8>) form when v
// holds non-ASCII characters, whitespace or control characters (the same
// rule as the internetarchive library's needs_quote).
func metaHeaderValue(v string) string {
	for i := 0; i < len(v); i++ {
		if b := v[i]; b >= utf8.RuneSelf || b <= ' ' || b == 0x7f {
			return "uri(" + quote(v, "") + ")"
		}
	}
	return v
}

// quote percent-encodes s like Python's urllib.parse.quote: letters, digits
// and "-_.~" stay as they are, and so do the bytes in safe.
func quote(s, safe string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isUnreserved(c) || strings.IndexByte(safe, c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[c>>4])
		b.WriteByte(hexDigits[c&15])
	}
	return b.String()
}

func isUnreserved(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
		c == '-' || c == '_' || c == '.' || c == '~'
}
