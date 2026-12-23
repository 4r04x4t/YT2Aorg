package iarchive

import (
	"context"
	"crypto/md5" // #nosec G501 -- IA-S3 verifies uploads with MD5 checksums
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ErrAuth reports that IA-S3 rejected the access keys. The error never
// contains the keys.
var ErrAuth = errors.New("internet archive rejected the access keys; check IA_ACCESS_KEY_ID and IA_SECRET_ACCESS_KEY (https://archive.org/account/s3.php)")

// localFile is an open file of the item, ready to be streamed.
type localFile struct {
	domain.File
	f    *os.File
	size int64
}

// Upload creates the item and uploads its files in order through IA-S3, one
// PUT per file. The first request creates the bucket and carries the item
// metadata and the total size; derivation is queued only after the last
// file. Bodies are streamed from disk with a known Content-Length and
// Content-MD5. Failed requests are retried per the RetryPolicy.
func (c *Client) Upload(ctx context.Context, item domain.Item) error {
	return c.upload(ctx, item, nil)
}

// UploadWithRetryCharge charges retries and any growth beyond the file sizes
// already charged by the caller before sending those bytes.
func (c *Client) UploadWithRetryCharge(
	ctx context.Context, item domain.Item, charge func(context.Context, int64) error,
) error {
	if charge == nil {
		return errors.New("upload: missing retry charge function")
	}
	return c.upload(ctx, item, charge)
}

func (c *Client) upload(ctx context.Context, item domain.Item, charge func(context.Context, int64) error) error {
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
		if charge != nil {
			if lf.Size < 0 {
				return fmt.Errorf("upload %s: negative accounted size", lf.Name)
			}
			if lf.size > lf.Size {
				if err := charge(ctx, lf.size-lf.Size); err != nil {
					return fmt.Errorf("charge upload %s: %w", lf.Name, err)
				}
			}
		}
		h := http.Header{}
		if i == 0 {
			h = metadataHeaders(item.Metadata)
			h.Set("x-amz-auto-make-bucket", "1")
			h.Set("x-archive-size-hint", strconv.FormatInt(total, 10))
		}
		if i < len(files)-1 {
			h.Set("x-archive-queue-derive", "0")
		}
		if err := c.putFile(ctx, item.Identifier, lf, h, charge); err != nil {
			return err
		}
	}
	return nil
}

// Append uploads files into an existing item without sending item metadata or
// create/size-hint headers. File names must be unique and the item identifier
// must remain unchanged.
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
	for index, file := range files {
		header := http.Header{}
		if index < len(files)-1 {
			header.Set("x-archive-queue-derive", "0")
		}
		if err := c.putFile(ctx, item.Identifier, file, header, nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) checkUpload(item domain.Item) error {
	if c.creds.AccessKey == "" || c.creds.SecretKey == "" {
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
	sum, err := fileMD5(ctx, lf.f, lf.size)
	if err != nil {
		return fmt.Errorf("upload %s: %w", lf.Name, err)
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
			ctx, body = c.watchBody(ctx, c.limitBody(ctx, io.NewSectionReader(lf.f, 0, lf.size)))
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, body)
		if err != nil {
			return nil, err
		}
		req.ContentLength = lf.size
		for k, v := range extra {
			req.Header[k] = v
		}
		req.Header.Set("Authorization", "LOW "+c.creds.AccessKey+":"+c.creds.SecretKey)
		// IA-S3 expects the hex digest, as the internetarchive library sends it.
		req.Header.Set("Content-MD5", sum)
		return req, nil
	})
	if err != nil {
		return fmt.Errorf("upload %s/%s: %w", identifier, lf.Name, err)
	}
	if resp.StatusCode/100 == 3 {
		// The client never follows redirects of a PUT (see
		// withRedirectPolicy): that would resend the keys and could turn
		// the PUT into a GET whose 200 looks like success.
		_ = resp.Body.Close()
		return fmt.Errorf("upload %s/%s: unexpected redirect (HTTP %d) to %q", identifier, lf.Name, resp.StatusCode, c.redact(resp.Header.Get("Location")))
	}
	if resp.StatusCode/100 == 2 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return resp.Body.Close()
	}
	herr := c.readHTTPError(resp)
	if resp.StatusCode == http.StatusForbidden && (herr.Code == "InvalidAccessKeyId" || herr.Code == "SignatureDoesNotMatch") {
		return fmt.Errorf("upload %s/%s: %w (%s)", identifier, lf.Name, ErrAuth, herr.Code)
	}
	return fmt.Errorf("upload %s/%s: %w", identifier, lf.Name, herr)
}

// metadataHeaders encodes item metadata as IA-S3 headers. A key with one
// value becomes x-archive-meta-<key>; several values become
// x-archive-meta01-<key>, x-archive-meta02-<key>, … Underscores in keys are
// sent as "--", which IA-S3 turns back into "_".
func metadataHeaders(md domain.Metadata) http.Header {
	h := http.Header{}
	for key, values := range md {
		name := strings.ReplaceAll(strings.ToLower(key), "_", "--")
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
