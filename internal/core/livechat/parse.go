package livechat

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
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
	return parseReader(strings.NewReader(string(data)))
}

type chatLine struct {
	Replay chatReplay `json:"replayChatItemAction"`
	Offset string     `json:"videoOffsetTimeMsec"`
}

type chatReplay struct {
	Actions []chatAction `json:"actions"`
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

func parseReader(reader io.Reader) ([]Message, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), maxScanLine)
	var messages []Message
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		parsed, err := parseLine([]byte(line))
		if err != nil {
			return nil, err
		}
		messages = append(messages, parsed...)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("parse live chat: %w", err)
	}
	return messages, nil
}

func parseLine(data []byte) ([]Message, error) {
	var line chatLine
	if err := json.Unmarshal(data, &line); err != nil {
		return nil, fmt.Errorf("parse live chat line: %w", err)
	}
	offset, err := parseOffset(line.Offset)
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
		messages = append(messages, message)
	}
	return messages, nil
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
