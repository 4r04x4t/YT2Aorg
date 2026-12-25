package comments

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/metadata"
)

// maxCommentBytes bounds the input that one comment may take, and with it the
// memory. YouTube allows 10,000 characters.
const maxCommentBytes = 1 << 20

var (
	errTooLarge = fmt.Errorf("%w: one comment is larger than %d bytes", domain.ErrInvalidInfo, maxCommentBytes)
	errNoList   = fmt.Errorf("%w: this is not a list of comments", domain.ErrInvalidInfo)
	// errLimit ends the reading; it never leaves the package.
	errLimit = errors.New("limit reached")
)

// Summary describes a list of cleaned comments.
type Summary struct {
	// ID and Extractor name the video that the comments belong to, as yt-dlp
	// does; "" when the document does not tell.
	ID, Extractor string
	// Count and Bytes are what was kept.
	Count int
	Bytes int64
	// Offered is false when the page has no comment section, for example
	// because comments are turned off.
	Offered bool
	// Finished reports that yt-dlp reached the end of the list, or the number of
	// comments it was asked for.
	Finished bool
	// Cut is CutLimit or CutSize when one of the limits ended the list here.
	Cut domain.CommentCut
	// LongestThread is the most replies that one comment has in the list.
	LongestThread int
}

// Clean reads yt-dlp's {"id": …, "comments": […], "comment_count": n} from r and writes
// the comments to w, one JSON object per line and without private data, until
// a limit is reached. After an error the summary describes the lines written
// before it; they are complete and can be used.
func Clean(w io.Writer, r io.Reader, limits domain.CommentOptions) (Summary, error) {
	c := cleaner{w: w, limits: limits.WithDefaults(), input: &boundedReader{r: r}}
	c.dec = json.NewDecoder(c.input)
	c.dec.UseNumber()
	err := c.document()
	if errors.Is(err, errLimit) {
		err = nil
	}
	return c.sum, err
}

type cleaner struct {
	w      io.Writer
	limits domain.CommentOptions
	input  *boundedReader
	dec    *json.Decoder
	line   bytes.Buffer
	sum    Summary
	// replies counts the replies since the last comment that is not one.
	replies int
}

func (c *cleaner) document() error {
	if start, err := c.token(); err != nil {
		return err
	} else if start != json.Delim('{') {
		return errNoList
	}
	for c.more() {
		key, err := c.token()
		if err != nil {
			return err
		}
		if key == "comments" {
			if err := c.list(); err != nil {
				return err
			}
			continue
		}
		value, err := c.value()
		if err != nil {
			return err
		}
		c.note(key, value)
	}
	_, err := c.token()
	return err
}

// note takes over what the document says besides the comments.
func (c *cleaner) note(key, value any) {
	text, _ := value.(string)
	switch key {
	case "id":
		c.sum.ID = text
	case "extractor":
		c.sum.Extractor = text
	case "comment_count":
		_, c.sum.Finished = value.(json.Number)
	}
}

// list reads the comments themselves; null means that there is no section.
func (c *cleaner) list() error {
	start, err := c.token()
	switch {
	case err != nil:
		return err
	case start == nil:
		return nil
	case start != json.Delim('['):
		return errNoList
	}
	c.sum.Offered = true
	for c.more() {
		if c.sum.Count >= c.limits.Limit {
			c.sum.Cut = domain.CutLimit
			return errLimit
		}
		value, err := c.value()
		if err != nil {
			return err
		}
		if comment, ok := value.(map[string]any); ok {
			if err := c.keep(comment); err != nil {
				return err
			}
		}
	}
	_, err = c.token()
	return err
}

// keep writes one comment. Like yt-dlp's info.json, the result has no empty and
// no internal fields.
func (c *cleaner) keep(comment map[string]any) error {
	for key, value := range comment {
		if value == nil || strings.HasPrefix(key, "__") {
			delete(comment, key)
		}
	}
	c.line.Reset()
	encoder := json.NewEncoder(&c.line)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(metadata.ScrubComment(comment)); err != nil {
		return fmt.Errorf("%w: %v", domain.ErrInvalidInfo, err)
	}
	size := int64(c.line.Len())
	if c.sum.Bytes+size > c.limits.MaxBytes {
		c.sum.Cut = domain.CutSize
		return errLimit
	}
	if _, err := c.w.Write(c.line.Bytes()); err != nil {
		return fmt.Errorf("write comments: %w", err)
	}
	c.sum.Count++
	c.sum.Bytes += size
	if parent, _ := comment["parent"].(string); isReply(parent) {
		c.replies++
	} else {
		c.replies = 0
	}
	c.sum.LongestThread = max(c.sum.LongestThread, c.replies)
	return nil
}

// isReply tells from the parent of a comment whether it is a reply.
func isReply(parent string) bool { return parent != "" && parent != "root" }

func (c *cleaner) token() (json.Token, error) {
	c.allowMore()
	token, err := c.dec.Token()
	return token, invalid(err)
}

func (c *cleaner) value() (any, error) {
	c.allowMore()
	var value any
	err := c.dec.Decode(&value)
	return value, invalid(err)
}

func (c *cleaner) more() bool {
	c.allowMore()
	return c.dec.More()
}

// allowMore lets the decoder read one more comment.
func (c *cleaner) allowMore() { c.input.limit = c.dec.InputOffset() + maxCommentBytes }

// invalid turns a decoding error into one that says what is wrong with the
// input. A cut-off document ends with io.EOF or io.ErrUnexpectedEOF.
func invalid(err error) error {
	if err == nil || errors.Is(err, domain.ErrInvalidInfo) {
		return err
	}
	return fmt.Errorf("%w: the list of comments cannot be read: %v", domain.ErrInvalidInfo, err)
}

// boundedReader fails once it is asked for more than limit bytes in total.
// Without it, a document that never ends a string would be read into memory as
// a whole.
type boundedReader struct {
	r     io.Reader
	read  int64
	limit int64
}

// Read implements io.Reader.
func (b *boundedReader) Read(p []byte) (int, error) {
	left := b.limit - b.read
	if left <= 0 {
		return 0, errTooLarge
	}
	n, err := b.r.Read(p[:min(int64(len(p)), left)])
	b.read += int64(n)
	return n, err
}
