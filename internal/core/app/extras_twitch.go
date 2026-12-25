package app

import (
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// Reasons why Twitch has no chat replay, or not all of it.
var (
	ErrChatRefused = errors.New("the site does not hand out this chat")
	ErrChatGone    = errors.New("the site no longer has this video")
	// ErrChatGap means that the replay reaches its end, but lacks messages of a
	// second in which very many were written.
	ErrChatGap = errors.New("a second has more messages than the site hands out")
	// ErrChatBusy means that the site wanted no more requests for the chat. It is no
	// bot check: everything else of the site goes on.
	ErrChatBusy = errors.New("the site wants no more requests for this chat for now")
)

const (
	// maxEmotes and maxEmoteBytes bound the pictures of the emotes of one chat.
	// emoteRoom is the room for them: downloaded, in the archive, and as text in the
	// page.
	maxEmotes     = 1_000
	maxEmoteBytes = 8 << 20
	emoteRoom     = 30_000_000
	// chatShare is the part of a broadcast's length that its chat may take. About
	// 5,000 requests for 300,000 messages are half an hour.
	chatShare = 4
	// longestVideo bounds that for a length that cannot be right: a week.
	longestVideo = 7 * 24 * 3600
)

var (
	errEmoteLimit    = fmt.Errorf("no more than %d emotes and %d MB of them are fetched for one video", maxEmotes, maxEmoteBytes>>20)
	errEmotesRefused = fmt.Errorf("%d emotes in a row could not be fetched, so no more were requested", maxPictureFailures)
)

// planTwitch is PlanExtras for Twitch, which has no comments under its videos. Its
// chat replays are fetched without yt-dlp, whose metadata does not mention them.
func planTwitch(info domain.Info, comments domain.CommentOptions, chat domain.ChatMode) ExtrasPlan {
	plan := ExtrasPlan{
		NoComments: comments.Enabled(),
		// A running broadcast that Twitch keeps is archived after its end.
		Recording: info.LiveStatus == "is_live" && !info.KeptBySite,
	}
	if chat.Enabled() && twitch.IsVideo(info) {
		plan.Chat, plan.Twitch = chat, true
	}
	plan.NoChat = chat.Enabled() && twitch.IsStream(info)
	return plan
}

// chatTimeout is how long the chat replay of a video may take.
func (p *ExtrasPipeline) chatTimeout(info domain.Info) time.Duration {
	if !twitch.IsVideo(info) {
		return p.timeout()
	}
	length := time.Duration(min(max(info.Duration, 0), longestVideo)) * time.Second
	return max(p.timeout(), length/chatShare)
}

// pictureBounds limit the requests for the pictures of one chat.
type pictureBounds struct {
	count int
	bytes int64
	// limit and refused are the errors that end them.
	limit, refused error
}

func (f *pictureFetcher) bounds() pictureBounds {
	if f.emotes {
		return pictureBounds{maxEmotes, maxEmoteBytes, errEmoteLimit, errEmotesRefused}
	}
	return pictureBounds{maxPictures, maxPictureBytes, errPictureLimit, errPicturesRefused}
}
