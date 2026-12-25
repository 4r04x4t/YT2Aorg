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
	"unicode"
)

const maxScanLine = 8 << 20

// Message is the public data shown by one live-chat message.
type Message struct {
	Author     string
	ChannelID  string
	ChannelURL string
	Badges     []string
	Text       string
	// Parts are the pieces of Text when the site tells which of them are emotes.
	Parts     []Part
	Offset    time.Duration
	AvatarURL string
}

// Parse reads newline-delimited public live-chat JSON, as yt-dlp writes it for
// YouTube or as Twitch sends it.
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

// pictures returns the first picture URL of every author who has one, and how
// often each emote is used. It reads the whole file, so it also proves that the
// chat can be rendered.
func (r recording) pictures() (urls map[string]string, emotes map[string]int, warnings []error, err error) {
	urls, emotes = make(map[string]string), make(map[string]int)
	cutOff, err := r.each(func(message Message) bool {
		countEmotes(emotes, message)
		if author := authorKey(message); message.AvatarURL != "" && urls[author] == "" {
			urls[author] = message.AvatarURL
		}
		return true
	})
	if err != nil {
		return nil, nil, nil, err
	}
	if cutOff {
		warnings = append(warnings, errors.New("live chat ends with an incomplete line, which the replay leaves out"))
	}
	return urls, emotes, warnings, nil
}

// chatLine is one line of the file. In a chat replay the time is part of the
// action; in chat captured live it stands next to it and counts from the
// moment the chat was joined.
type chatLine struct {
	Replay chatReplay `json:"replayChatItemAction"`
	Offset string     `json:"videoOffsetTimeMsec"`
	Live   bool       `json:"isLive"`
	// Node is the message of a Twitch chat, which has none of the other fields.
	Node *twitchComment `json:"node"`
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
	// TimestampText is the time that a replay shows, such as "1:02" or "-0:31".
	TimestampText simpleText `json:"timestampText"`
}

type chatRuns struct {
	Runs []chatRun `json:"runs"`
}

type chatRun struct {
	Text  string    `json:"text"`
	Emoji chatEmoji `json:"emoji"`
}

// chatEmoji is an emoji. EmojiID is the character itself, but for one that a
// channel has made it is only a number for its picture.
type chatEmoji struct {
	Shortcuts []string `json:"shortcuts"`
	EmojiID   string   `json:"emojiId"`
	Custom    bool     `json:"isCustomEmoji"`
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
	if line.Node != nil {
		return []Message{line.Node.message()}, nil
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
			Offset:     renderer.offset(line.Live, offset, streamStart),
			AvatarURL:  lastThumbnail(renderer.AuthorPhoto.Thumbnails),
		}
		messages = append(messages, message)
	}
	return messages, nil
}

// offset returns the time of a message in the stream. position is what the line
// says, and streamStart when the stream began, if known.
func (r *chatRenderer) offset(live bool, position time.Duration, streamStart time.Time) time.Duration {
	switch {
	case live && !streamStart.IsZero():
		return sinceStart(r.TimestampUsec, streamStart, position)
	case !live && position == 0:
		return -beforeStart(r.TimestampText.SimpleText)
	}
	return position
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

// maxBefore is the longest time before the start that is believed.
const maxBefore = 1000 * time.Hour

// beforeStart returns how long before the start of the stream a message was
// written. A replay puts all of these at the position 0 of the video, and only
// the time that it shows, such as "-1:02:03", tells more. It is 0 for all others.
func beforeStart(shown string) time.Duration {
	digits, negative := strings.CutPrefix(strings.Replace(shown, "\u2212", "-", 1), "-")
	parts := strings.Split(digits, ":")
	if !negative || len(parts) > 3 {
		return 0
	}
	var seconds uint64
	for _, part := range parts {
		number, err := strconv.ParseUint(part, 10, 32)
		if err != nil {
			return 0
		}
		seconds = 60*seconds + number
	}
	if seconds > uint64(maxBefore/time.Second) {
		return 0
	}
	return time.Duration(seconds) * time.Second // #nosec G115 -- limited above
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
		text.WriteString(run.Emoji.text())
	}
	return text.String()
}

// text returns the character, or the name when there is no such character.
func (e chatEmoji) text() string {
	isCharacter := strings.ContainsFunc(e.EmojiID, func(r rune) bool { return r > unicode.MaxASCII })
	if len(e.Shortcuts) > 0 && (e.Custom || !isCharacter) {
		return e.Shortcuts[0]
	}
	return e.EmojiID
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
