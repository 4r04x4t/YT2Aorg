package domain

import (
	"errors"
	"fmt"
	"time"
)

// CommentMode selects which comments of a video are archived with it.
type CommentMode string

// Supported comment modes.
const (
	CommentsOff CommentMode = "off"
	// CommentsTop archives the most relevant comments, in the site's order, with
	// a few replies each.
	CommentsTop CommentMode = "top"
	// CommentsAll archives every comment up to the limits, newest first.
	CommentsAll CommentMode = "all"
)

// Comment limits. A comment takes about 670 bytes in the info.json (measured on
// real videos), so 5000 of them are about 3.4 MB.
const (
	DefaultTopComments = 500
	// TopReplies is how many replies CommentsTop keeps of each comment. Without
	// it, one long discussion would use up the whole limit.
	TopReplies                = 10
	DefaultAllComments        = 5_000
	MaxComments               = 50_000
	DefaultCommentBytes int64 = 20_000_000
	MaxCommentBytes     int64 = 200_000_000
)

// ErrInvalidExtras reports a comment or chat setting that does not exist or is
// out of range.
var ErrInvalidExtras = errors.New("invalid comments or chat setting")

// CommentOptions selects the comments to archive and bounds them. The zero
// value of a field means that it is not set.
type CommentOptions struct {
	Mode CommentMode `json:"mode,omitempty"`
	// Limit is the most comments per video, replies included.
	Limit int `json:"limit,omitempty"`
	// MaxBytes is the most bytes that the comments may add to the info.json.
	MaxBytes int64 `json:"max_bytes,omitempty"`
}

// Enabled reports whether comments are to be archived.
func (o CommentOptions) Enabled() bool { return o.Mode == CommentsTop || o.Mode == CommentsAll }

// Or returns o with every field that is not set taken from fallback.
func (o CommentOptions) Or(fallback CommentOptions) CommentOptions {
	if o.Mode == "" {
		o.Mode = fallback.Mode
	}
	if o.Limit == 0 {
		o.Limit = fallback.Limit
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = fallback.MaxBytes
	}
	return o
}

// WithDefaults returns o with the default limits of its mode filled in.
func (o CommentOptions) WithDefaults() CommentOptions {
	limits := CommentOptions{Limit: DefaultAllComments, MaxBytes: DefaultCommentBytes}
	if o.Mode == CommentsTop {
		limits.Limit = DefaultTopComments
	}
	return o.Or(limits)
}

// Validate checks every field that is set.
func (o CommentOptions) Validate() error {
	switch o.Mode {
	case "", CommentsOff, CommentsTop, CommentsAll:
	default:
		return fmt.Errorf("%w: comments must be off, top or all, not %q", ErrInvalidExtras, o.Mode)
	}
	if o.Limit < 0 || o.Limit > MaxComments {
		return fmt.Errorf("%w: the comment limit must be 0-%d", ErrInvalidExtras, MaxComments)
	}
	if o.MaxBytes < 0 || o.MaxBytes > MaxCommentBytes {
		return fmt.Errorf("%w: the size of the comments must be 0-%d bytes", ErrInvalidExtras, MaxCommentBytes)
	}
	return nil
}

// Enabled reports whether chat is to be archived.
func (m ChatMode) Enabled() bool { return m == ChatMessages || m == ChatMessagesAndAvatars }

// Or returns m, or fallback when m is not set.
func (m ChatMode) Or(fallback ChatMode) ChatMode {
	if m == "" {
		return fallback
	}
	return m
}

// Validate checks that m exists; "" means that it is not set.
func (m ChatMode) Validate() error {
	if m == "" || m == ChatOff || m.Enabled() {
		return nil
	}
	return fmt.Errorf("%w: chat must be off, messages or messages+avatars, not %q", ErrInvalidExtras, m)
}

// CommentCut says why an item lacks some of the comments of its video.
type CommentCut string

// Reasons for missing comments.
const (
	// CutNone means that the list is complete as far as anybody can tell.
	CutNone CommentCut = ""
	// CutLimit and CutSize mean that a limit in the settings was reached, and
	// CutRoom that the disk or the data cap had no room for more.
	CutLimit CommentCut = "limit"
	CutSize  CommentCut = "size"
	CutRoom  CommentCut = "room"
	// CutSelection means that CommentsTop left out replies.
	CutSelection CommentCut = "selection"
	// CutStopped means that fetching ended early.
	CutStopped CommentCut = "stopped"
	// CutFewer means that the site sent noticeably fewer comments than its page
	// announces, for no reason that is known.
	CutFewer CommentCut = "fewer"
)

// CommentsReport describes the comments in an item.
type CommentsReport struct {
	// Count is how many comments the item holds.
	Count int `json:"count,omitempty"`
	// Total is how many the page announced, 0 when it did not tell. Sites round
	// large numbers and count hidden comments, so it can be a little more than
	// Count although nothing is missing.
	Total int        `json:"total,omitempty"`
	Cut   CommentCut `json:"cut,omitempty"`
}

// ChatReport describes the chat replay in an item.
type ChatReport struct {
	// Lines is the number of recorded chat events.
	Lines int `json:"lines,omitempty"`
	// Last is the position of the last event in the video, and Length the length
	// of the video; 0 when unknown. A site can end a replay early without saying
	// so, which only these two numbers show.
	Last   time.Duration `json:"last,omitempty"`
	Length time.Duration `json:"length,omitempty"`
	// Page reports whether the readable replay page is there, too, and Avatars and
	// Emotes whether the pictures of the authors and of the emotes are.
	Page    bool `json:"page,omitempty"`
	Avatars bool `json:"avatars,omitempty"`
	Emotes  bool `json:"emotes,omitempty"`
	// MissingPictures is how many of these pictures could not be fetched.
	MissingPictures int `json:"missing_pictures,omitempty"`
	// Incomplete means that messages are missing: fetching ended early or, with Gap,
	// the site left out some of a second in which very many were written.
	Incomplete bool `json:"incomplete,omitempty"`
	Gap        bool `json:"gap,omitempty"`
}

// ExtrasReport says which extras an item holds; nil fields are not there.
type ExtrasReport struct {
	Comments *CommentsReport `json:"comments,omitempty"`
	Chat     *ChatReport     `json:"chat,omitempty"`
}
