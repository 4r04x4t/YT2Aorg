package iarchive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// keyCheckTimeout bounds CheckKeys, which must not hold up an upload.
	keyCheckTimeout = 30 * time.Second
	// maxKeyAnswer caps the size of the answer to CheckKeys.
	maxKeyAnswer = 64 << 10
	// maxServerText caps how much of an error answer an error quotes.
	maxServerText = 200
)

// ErrAuth reports that IA-S3 rejected the access keys. The error never
// contains the keys. It wraps domain.ErrArchiveKeys.
var ErrAuth = fmt.Errorf("%w; check IA_ACCESS_KEY_ID and IA_SECRET_ACCESS_KEY (https://archive.org/account/s3.php)", domain.ErrArchiveKeys)

// errKeyCheck reports an answer to CheckKeys that settles nothing.
var errKeyCheck = errors.New("internet archive did not say whether the access keys are valid")

// CheckKeys asks IA-S3 whether it accepts the access keys, without uploading
// anything. It sends the check_auth request of the internetarchive library
// once, without retries. A rejection wraps domain.ErrArchiveKeys; any other
// error, such as an answer that does not mention the keys, means that the
// question was not answered, not that the keys are bad.
func (c *Client) CheckKeys(ctx context.Context) error {
	if creds := c.keys.get(); creds.AccessKey == "" || creds.SecretKey == "" {
		return fmt.Errorf("%w: %w", domain.ErrArchiveKeys, ErrNoCredentials)
	}
	once := *c
	once.retry.MaxAttempts = 1
	resp, err := once.doBuffered(ctx, keyCheckTimeout, maxKeyAnswer, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.s3URL+"/?check_auth=1", nil)
		if err == nil {
			c.authorize(req)
		}
		return req, err
	})
	if err != nil {
		return fmt.Errorf("check access keys: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("check access keys: %w", refusal(c.readHTTPError(resp)))
	}
	defer resp.Body.Close()
	var answer struct {
		Authorized *bool  `json:"authorized"`
		Username   string `json:"username"`
		Error      string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return fmt.Errorf("%w: %w", errKeyCheck, err)
	}
	switch {
	case answer.Error != "" && !aboutKeys(answer.Error):
		return fmt.Errorf("%w: %s", errKeyCheck, c.serverText(answer.Error))
	case answer.Error != "":
		return fmt.Errorf("%w (%s)", ErrAuth, c.serverText(answer.Error))
	case answer.Authorized != nil && !*answer.Authorized:
		return ErrAuth
	case answer.Authorized != nil || answer.Username != "":
		return nil
	}
	return errKeyCheck
}

// aboutKeys reports whether an error answer to CheckKeys blames the keys.
// archive.org reports its own outages in the same form, and those must not
// block archiving: when in doubt, the first upload decides.
func aboutKeys(text string) bool {
	text = strings.ToLower(text)
	return slices.ContainsFunc([]string{"key", "signature", "secret", "credential"}, func(word string) bool {
		return strings.Contains(text, word)
	})
}

// serverText returns text from the server in a form that may be shown.
func (c *Client) serverText(text string) string {
	text = c.redact(text)
	if len(text) > maxServerText {
		text = strings.ToValidUTF8(text[:maxServerText], "") + "…"
	}
	return text
}

// authorize adds the IA-S3 keys to req.
func (c *Client) authorize(req *http.Request) {
	creds := c.keys.get()
	req.Header.Set("Authorization", "LOW "+creds.AccessKey+":"+creds.SecretKey)
}

// refusal marks a failed IA-S3 request as permanent when S3 itself refused
// the keys or the access, or when the archive's spam check did. A 401 or 403 without an S3 error code may come from
// something in between, so it stays an ordinary HTTP error.
func refusal(e *httpError) error {
	if e.Spam {
		return fmt.Errorf("%w: %w", domain.ErrArchiveSpam, e)
	}
	if e.Code == "" || (e.Status != http.StatusForbidden && e.Status != http.StatusUnauthorized) {
		return e
	}
	if e.Code == "InvalidAccessKeyId" || e.Code == "SignatureDoesNotMatch" {
		return fmt.Errorf("%w (%s)", ErrAuth, e.Code)
	}
	return fmt.Errorf("%w: %w", domain.ErrArchiveAccess, e)
}
