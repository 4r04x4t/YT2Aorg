package iarchive

import (
	"context"
	"errors"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// refusedBefore returns the error of an upload that must not be sent, because
// the archive has refused one to this item, or because of a hold. When the memory
// cannot be read, nothing is sent either.
func (c *Client) refusedBefore(ctx context.Context, identifier string) error {
	if c.refusals == nil {
		return nil
	}
	refusal, found, err := c.refusals.Refusal(ctx, identifier)
	if err != nil {
		return fmt.Errorf("upload %s: look for an earlier refusal: %w", identifier, err)
	}
	if !found {
		return c.held(ctx)
	}
	cause := domain.ErrArchiveRefused
	if refusal.Spam {
		cause = domain.ErrArchiveSpam
	}
	return fmt.Errorf("upload %s: %w: it was refused before, so it is not sent again: %s",
		identifier, cause, refusal.Message)
}

// held returns domain.ErrUploadsHeld while nothing may be sent at all. An upload can
// wait for hours and take as long, so it asks before every try and before the last
// bytes of a file: without them the archive stores nothing.
func (c *Client) held(ctx context.Context) error {
	if c.refusals == nil {
		return nil
	}
	hold, err := c.refusals.UploadHold(ctx)
	if err != nil {
		return fmt.Errorf("look whether uploads are held: %w", err)
	}
	return hold.Err()
}

// remember notes that err refused an upload to the item, and returns err. A
// stop of the program must not lose it.
func (c *Client) remember(ctx context.Context, identifier string, err error) error {
	if c.refusals == nil || !errors.Is(err, domain.ErrArchiveRefused) {
		return err
	}
	noteErr := c.refusals.RememberRefusal(context.WithoutCancel(ctx), domain.Refusal{
		Identifier: identifier, Spam: errors.Is(err, domain.ErrArchiveSpam), Message: err.Error(),
	})
	return errors.Join(err, noteErr)
}

// nothingSent marks err of an upload that sent no file. An item that existed
// already may hold some from before.
func nothingSent(err error, existing bool) error {
	if existing {
		return err
	}
	return fmt.Errorf("%w: %w", domain.ErrNothingUploaded, err)
}
