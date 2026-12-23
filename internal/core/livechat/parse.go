package livechat

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

const maxScanLine = 8 << 20

// Message is the public data shown by one live-chat message.
type Message struct {
	Author     string
	ChannelID  string
	ChannelURL string
	Badges     []string
	Text       string
	Offset     time.Duration
	AvatarURL  string
}

// Parse reads yt-dlp's newline-delimited public live-chat JSON.
func Parse(data []byte) ([]Message, error) {
	var messages []Message
	_, err := scan(bytes.NewReader(data), time.Time{}, func(message Message) bool {
		messages = append(messages, message)
		return true
	})
	if err != nil {
		return nil, err
	}
	return messages, nil
}

// recording is a chat file written by the recorder.
type recording struct {
	path        string
	streamStart time.Time
}

// each passes the messages to yield in file order until it returns false. See
// scan for cutOff.
func (r recording) each(yield func(Message) bool) (cutOff bool, err error) {
	f, err := os.Open(r.path) // #nosec G304 -- recorder-owned private file
	if err != nil {
		return false, fmt.Errorf("open live chat: %w", err)
	}
	defer func() { _ = f.Close() }()
	return scan(f, r.streamStart, yield)
}

// avatarURLs returns the first picture URL of every author who has one. It
// reads the whole file, so it also proves that the chat can be rendered.
func (r recording) avatarURLs() (urls map[string]string, warnings []error, err error) {
	urls = make(map[string]string)
	cutOff, err := r.each(func(message Message) bool {
		if author := authorKey(message); message.AvatarURL != "" && urls[author] == "" {
			urls[author] = message.AvatarURL
		}
		return true
	})
	if err != nil {
		return nil, nil, err
	}
	if cutOff {
		warnings = append(warnings, errors.New("live chat ends with an incomplete line, which the replay leaves out"))
	}
	return urls, warnings, nil
}

// chatLine is one line of the file. In a chat replay the time is part of the
// action; in chat captured live it stands next to it and counts from the
// moment the chat was joined.
type chatLine struct {
	Replay chatReplay `json:"replayChatItemAction"`
	Offset string     `json:"videoOffsetTimeMsec"`
	Live   bool       `json:"isLive"`
}

type chatReplay struct {
	Actions []chatAction `json:"actions"`
	Offset  string       `json:"videoOffsetTimeMsec"`
}

type chatAction struct {
	Add chatAddAction `json:"addChatItemAction"`
}

type chatAddAction struct {
	Item chatItem `json:"item"`
}

type chatItem struct {
	Text       *chatRenderer `json:"liveChatTextMessageRenderer"`
	Paid       *chatRenderer `json:"liveChatPaidMessageRenderer"`
	Membership *chatRenderer `json:"liveChatMembershipItemRenderer"`
}

type chatRenderer struct {
	Message       chatRuns    `json:"message"`
	HeaderSubtext chatRuns    `json:"headerSubtext"`
	Author        simpleText  `json:"authorName"`
	AuthorID      string      `json:"authorExternalChannelId"`
	AuthorPhoto   thumbnails  `json:"authorPhoto"`
	AuthorBadges  []chatBadge `json:"authorBadges"`
	TimestampUsec string      `json:"timestampUsec"`
}

type chatRuns struct {
	Runs []chatRun `json:"runs"`
}

type chatRun struct {
	Text  string    `json:"text"`
	Emoji chatEmoji `json:"emoji"`
}

type chatEmoji struct {
	Shortcuts []string `json:"shortcuts"`
	EmojiID   string   `json:"emojiId"`
}

type simpleText struct {
	SimpleText string `json:"simpleText"`
}

type thumbnails struct {
	Thumbnails []thumbnail `json:"thumbnails"`
}

type thumbnail struct {
	URL string `json:"url"`
}

type chatBadge struct {
	Renderer badgeRenderer `json:"liveChatAuthorBadgeRenderer"`
}

type badgeRenderer struct {
	Tooltip string `json:"tooltip"`
	Icon    struct {
		IconType string `json:"iconType"`
	} `json:"icon"`
}

// scan reads one JSON document per line. An unreadable line is an error,
// except at the end of a file that has readable lines: there it was cut off,
// which happens when the recorder is stopped.
func scan(reader io.Reader, streamStart time.Time, yield func(Message) bool) (cutOff bool, err error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), maxScanLine)
	var unreadable error
	for lines := 0; scanner.Scan(); {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if unreadable != nil {
			return false, unreadable
		}
		messages, err := parseLine(line, streamStart)
		if err != nil {
			if lines == 0 {
				return false, err
			}
			unreadable = err
			continue
		}
		lines++
		for _, message := range messages {
			if !yield(message) {
				return false, nil
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return false, fmt.Errorf("parse live chat: %w", err)
	}
	return unreadable != nil, nil
}

func parseLine(data []byte, streamStart time.Time) ([]Message, error) {
	var line chatLine
	if err := json.Unmarshal(data, &line); err != nil {
		return nil, fmt.Errorf("parse live chat line: %w", err)
	}
	raw := line.Replay.Offset
	if raw == "" {
		raw = line.Offset
	}
	offset, err := parseOffset(raw)
	if err != nil {
		return nil, err
	}
	messages := make([]Message, 0, len(line.Replay.Actions))
	for _, action := range line.Replay.Actions {
		item := action.Add.Item
		renderer := item.Text
		if renderer == nil {
			renderer = item.Paid
		}
		if renderer == nil {
			renderer = item.Membership
		}
		if renderer == nil {
			continue
		}
		text := renderRuns(renderer.Message)
		if text == "" {
			text = renderRuns(renderer.HeaderSubtext)
		}
		message := Message{
			Author:     renderer.Author.SimpleText,
			ChannelID:  renderer.AuthorID,
			ChannelURL: channelURL(renderer.AuthorID),
			Badges:     badgeNames(renderer.AuthorBadges),
			Text:       text,
			Offset:     offset,
			AvatarURL:  lastThumbnail(renderer.AuthorPhoto.Thumbnails),
		}
		if line.Live && !streamStart.IsZero() {
			message.Offset = sinceStart(renderer.TimestampUsec, streamStart, offset)
		}
		messages = append(messages, message)
	}
	return messages, nil
}

// sinceStart returns the time of a message in the stream, or fallback when the
// message has no time of its own.
func sinceStart(timestampUsec string, streamStart time.Time, fallback time.Duration) time.Duration {
	sent, err := strconv.ParseInt(timestampUsec, 10, 64)
	if err != nil {
		return fallback
	}
	return time.UnixMicro(sent).Sub(streamStart)
}

func parseOffset(raw string) (time.Duration, error) {
	if raw == "" {
		return 0, nil
	}
	milliseconds, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse live chat offset %q: %w", raw, err)
	}
	return time.Duration(milliseconds) * time.Millisecond, nil
}

func renderRuns(runs chatRuns) string {
	var text strings.Builder
	for _, run := range runs.Runs {
		if run.Text != "" {
			text.WriteString(run.Text)
			continue
		}
		if len(run.Emoji.Shortcuts) > 0 {
			text.WriteString(run.Emoji.Shortcuts[0])
		} else {
			text.WriteString(run.Emoji.EmojiID)
		}
	}
	return text.String()
}

func badgeNames(badges []chatBadge) []string {
	names := make([]string, 0, len(badges))
	for _, badge := range badges {
		name := badge.Renderer.Tooltip
		if name == "" {
			name = badge.Renderer.Icon.IconType
		}
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

func lastThumbnail(images []thumbnail) string {
	if len(images) == 0 {
		return ""
	}
	return images[len(images)-1].URL
}

func channelURL(id string) string {
	if id == "" {
		return ""
	}
	return "https://www.youtube.com/channel/" + id
}
