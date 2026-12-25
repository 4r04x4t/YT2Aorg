package app

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// maxPictures and maxPictureBytes bound the profile pictures of one chat.
	// avatarRoom is the room for them: downloaded, in the archive, and as text in
	// the page.
	maxPictures     = 2_000
	maxPictureBytes = 32 << 20
	avatarRoom      = 110_000_000
	// maxPictureFailures in a row mean that the server refuses the pictures and
	// not that one of them is gone.
	maxPictureFailures = 5
)

var (
	errPictureLimit    = fmt.Errorf("no more than %d profile pictures and %d MB of them are fetched for one video", maxPictures, maxPictureBytes>>20)
	errPicturesRefused = fmt.Errorf("%d profile pictures in a row could not be fetched, so no more were requested", maxPictureFailures)
)

// pictureFetcher bounds the requests for the pictures of one chat, either those of
// people or those of emotes. The chat processor asks for one picture after another
// and carries on after errors.
type pictureFetcher struct {
	fetcher ports.ChatAvatarFetcher
	emotes  bool
	// asked counts the authors or emotes with a picture, requests those it was
	// requested for, and failures the ones that failed in a row.
	asked, requests, failures int
	bytes                     int64
	// ended says why no more pictures are requested.
	ended error
}

// Fetch implements ports.ChatAvatarFetcher.
func (f *pictureFetcher) Fetch(ctx context.Context, url string) ([]byte, string, error) {
	f.asked++
	bounds := f.bounds()
	switch {
	case f.ended != nil:
	case ctx.Err() != nil:
		f.ended = ctx.Err()
	case f.fetcher == nil:
		f.ended = errors.New("profile pictures are not supported here")
	case f.requests >= bounds.count || f.bytes >= bounds.bytes:
		f.ended = bounds.limit
	case f.failures >= maxPictureFailures:
		f.ended = bounds.refused
	}
	if f.ended != nil {
		return nil, "", f.ended
	}
	f.requests++
	data, mime, err := f.fetcher.Fetch(ctx, url)
	f.bytes += int64(len(data))
	if err != nil {
		f.failures++
		return nil, "", err
	}
	f.failures = 0
	return data, mime, nil
}

// render builds the replay page and the archive of the pictures. missing is how
// many pictures of authors who have one, or of emotes, are not there.
func (f *pictureFetcher) render(
	ctx context.Context, chat livechat.Processor, raw domain.File, stem string, mode domain.ChatMode,
) (rendered livechat.Result, missing int, err error) {
	f.fetcher, chat.AvatarFetcher = chat.AvatarFetcher, f
	// The processor would stop without a word about how many are left out.
	chat.MaxAvatars, chat.MaxAvatarTotal = math.MaxInt, maxPictureBytes
	chat.MaxEmotes, chat.MaxEmoteTotal = math.MaxInt, maxEmoteBytes
	rendered, err = chat.Process(ctx, raw, stem, mode)
	if err != nil {
		return rendered, 0, err
	}
	return rendered, f.asked - rendered.Avatars - rendered.Emotes, nil
}
