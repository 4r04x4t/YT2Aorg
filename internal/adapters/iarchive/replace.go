package iarchive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// This file exists only for the one-off repair of the owner's own items.

// ErrOtherOriginal means that the item does not hold the file we have.
var ErrOtherOriginal = errors.New("the item does not hold exactly this original")

// HoldsOriginal checks that the item lists the file with the checksum of the local original.
func (c *Client) HoldsOriginal(ctx context.Context, identifier string, original domain.File) (sum string, err error) {
	files, err := openFiles(ctx, []domain.File{original})
	defer func() {
		for _, f := range files {
			_ = f.f.Close()
		}
	}()
	if err != nil {
		return "", err
	}
	if sum, err = fileMD5(ctx, files[0].f, files[0].size); err != nil {
		return "", err
	}
	return sum, c.lists(ctx, identifier, original.Name, files[0].size, sum)
}

func (c *Client) lists(ctx context.Context, identifier, name string, size int64, sum string) error {
	remote, err := c.remoteFiles(ctx, identifier)
	if err != nil {
		return err
	}
	listed, err := sameContent(expectedFile{name: name, size: size, md5: sum}, remote[name])
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrOtherOriginal, name, err)
	}
	if !listed {
		return fmt.Errorf("%w: %s is not listed", ErrOtherOriginal, name)
	}
	return nil
}

// Replace sends a new version of one file that is in the item with the checksum
// oldSum. archive.org keeps the old version under history/files/.
func (c *Client) Replace(ctx context.Context, identifier string, next domain.File, oldSize int64, oldSum string) error {
	if err := c.lists(ctx, identifier, next.Name, oldSize, oldSum); err != nil {
		return err
	}
	files, err := openFiles(ctx, []domain.File{next})
	defer func() {
		for _, f := range files {
			_ = f.f.Close()
		}
	}()
	if err != nil {
		return err
	}
	sum, err := fileMD5(ctx, files[0].f, files[0].size)
	if err != nil {
		return err
	}
	files[0].md5 = sum
	header := http.Header{}
	header.Set("X-Archive-Keep-Old-Version", "1")
	if err := c.putFile(ctx, identifier, files[0], header, nil); err != nil {
		return err
	}
	fmt.Println("sent, waiting until archive.org lists it")
	backup := fmt.Sprintf("history/files/%s.~1~", filepath.Base(next.Name))
	for {
		newErr := c.lists(ctx, identifier, next.Name, files[0].size, sum)
		oldErr := c.lists(ctx, identifier, backup, oldSize, oldSum)
		if newErr == nil {
			fmt.Println("the new file is listed; old version kept:", oldErr == nil, oldErr)
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), newErr)
		case <-time.After(time.Minute):
		}
	}
}
