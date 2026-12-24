package config

import (
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// defaultExtrasTimeout is how long fetching the comments, the chat replay or its
// pictures may take for one video.
const defaultExtrasTimeout = Duration(30 * time.Minute)

// CommentOptions returns the settings for the comments of a video.
func (c Config) CommentOptions() domain.CommentOptions {
	return domain.CommentOptions{
		Mode:     domain.CommentMode(c.Comments),
		Limit:    c.CommentsLimit,
		MaxBytes: int64(min(uint64(c.CommentsMaxSize), 1<<62)),
	}
}

// ChatMode returns the setting for chat.
func (c Config) ChatMode() domain.ChatMode { return domain.ChatMode(c.Chat) }

func (c Config) validateExtras() error {
	if err := c.CommentOptions().Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err := c.ChatMode().Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if c.ExtrasTimeout <= 0 {
		return fmt.Errorf("%w: extras_timeout must be positive", ErrInvalid)
	}
	return nil
}
