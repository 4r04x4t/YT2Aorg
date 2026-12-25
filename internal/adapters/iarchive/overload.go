package iarchive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// IA-S3 answers "503 SlowDown: Please reduce your request rate" for two very
// different reasons: the archive has no room for uploads right now, or its spam
// check does not want this one. Only the Resource field of the answer and the
// load check tell them apart, so this file reads both.

const (
	// spamVerdict is what IA-S3 writes when its spam check refused an upload.
	// The internetarchive library looks for the same words and stops there.
	spamVerdict = "appears to be spam"
	// limitCheckTimeout bounds the load check, which only decides about a wait.
	limitCheckTimeout = 30 * time.Second
	// maxLimitAnswer caps the size of the answer to the load check.
	maxLimitAnswer = 64 << 10
	// maxReason caps, in characters, how much of a reason an error quotes. It
	// leaves room for the whole spam message, which the archive wants back.
	maxReason = 500
)

// errLimitCheck reports an answer to the load check that settles nothing.
var errLimitCheck = errors.New("internet archive did not say whether it is overloaded")

var (
	mailAddress = regexp.MustCompile(`[^\s<>"'(),;:]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*`)
	accountName = regexp.MustCompile(`(?i)\b(from username )(?:.+?( appears to be spam)|\S+)`)
)

// looksLikeSpam reports whether the body of an answer holds a spam verdict.
func looksLikeSpam(body []byte) bool {
	return bytes.Contains(bytes.ToLower(body), []byte(spamVerdict))
}

// reason returns the Resource text of an IA-S3 error in a form that may be
// shown and stored. The archive names the uploader's account there, which is an
// e-mail address, so it is hidden; the archive's own address stays, because the
// user may have to write there. A text that repeats
// the signed request explains nothing and is left out, as the internetarchive
// library does.
func (c *Client) reason(resource string) string {
	if strings.Contains(resource, "'PUT") {
		return ""
	}
	text := c.withoutAccounts(strings.Join(strings.Fields(resource), " "))
	if runes := []rune(text); len(runes) > maxReason {
		text = string(runes[:maxReason]) + "…"
	}
	return text
}

// withoutAccounts removes the keys, account names and e-mail addresses from a
// text of the archive, except for the addresses of the archive itself.
func (c *Client) withoutAccounts(text string) string {
	text = accountName.ReplaceAllString(c.redact(text), "${1}[hidden]${2}")
	return mailAddress.ReplaceAllStringFunc(text, func(address string) string {
		if strings.HasSuffix(strings.ToLower(address), "@archive.org") {
			return address
		}
		return "[hidden]"
	})
}

// overloaded reports whether archive.org has no room for an upload to the item
// right now. A check without a clear answer counts as an overload, as in the
// internetarchive library: an archive that cannot say how busy it is has
// trouble of its own, and waiting does no harm.
func (c *Client) overloaded(ctx context.Context, identifier string) bool {
	over, err := c.overLimit(ctx, identifier)
	return err != nil || over
}

// overLimit asks the load check of IA-S3 once whether an upload to the item
// would be refused for the load
// (https://archive.org/developers/ias3.html#use-limits).
func (c *Client) overLimit(ctx context.Context, identifier string) (bool, error) {
	query := url.Values{"check_limit": {"1"}, "accesskey": {c.keys.get().AccessKey}, "bucket": {identifier}}
	once := *c
	once.retry.MaxAttempts = 1
	resp, err := once.doBuffered(ctx, limitCheckTimeout, maxLimitAnswer, func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, c.s3URL+"/?"+query.Encode(), nil)
	})
	if err != nil {
		return false, fmt.Errorf("check load: %w", c.redactErr(err))
	}
	defer resp.Body.Close()
	var answer struct {
		OverLimit *int `json:"over_limit"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return false, fmt.Errorf("%w: %w", errLimitCheck, err)
	}
	if resp.StatusCode != http.StatusOK || answer.OverLimit == nil {
		return false, fmt.Errorf("%w (HTTP %d)", errLimitCheck, resp.StatusCode)
	}
	return *answer.OverLimit != 0, nil
}
