package livechat

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// twitchComment is one chat message as Twitch sends it.
type twitchComment struct {
	// Author is nil when the account no longer exists.
	Author *struct {
		Login string `json:"login"`
		Name  string `json:"displayName"`
	} `json:"commenter"`
	// Second is the position in the video.
	Second  *float64 `json:"contentOffsetSeconds"`
	Message struct {
		Fragments []struct {
			Text  string `json:"text"`
			Emote *struct {
				ID string `json:"emoteID"`
			} `json:"emote"`
		} `json:"fragments"`
		Badges []struct {
			Set     string `json:"setID"`
			Version string `json:"version"`
		} `json:"userBadges"`
	} `json:"message"`
}

// message returns what a reader sees of the comment.
func (c *twitchComment) message() Message {
	message := Message{Author: c.author()}
	message.Offset, _ = c.offset()
	var text strings.Builder
	for _, fragment := range c.Message.Fragments {
		part := Part{Text: fragment.Text}
		if fragment.Emote != nil && emoteID.MatchString(fragment.Emote.ID) {
			part.Emote = fragment.Emote.ID
		}
		text.WriteString(part.Text)
		message.Parts = append(message.Parts, part)
	}
	message.Text = text.String()
	for _, badge := range c.Message.Badges {
		if badge.Set == "" {
			continue
		}
		name := badge.Set
		// "subscriber 12" says since how many months; a 0 or 1 says nothing.
		if version, err := strconv.Atoi(badge.Version); err == nil && version > 1 {
			name += " " + badge.Version
		}
		message.Badges = append(message.Badges, name)
	}
	return message
}

// author returns the name that the chat shows. The login follows when the name is
// not just another spelling of it, because only the login leads to the account.
func (c *twitchComment) author() string {
	switch {
	case c.Author == nil, c.Author.Name == "" && c.Author.Login == "":
		return "?"
	case c.Author.Name == "":
		return c.Author.Login
	case c.Author.Login == "", strings.EqualFold(c.Author.Name, c.Author.Login):
		return c.Author.Name
	}
	return c.Author.Name + " (" + c.Author.Login + ")"
}

func (c *twitchComment) offset() (time.Duration, bool) {
	if c.Second == nil {
		return 0, false
	}
	return time.Duration(min(max(*c.Second, 0), 1e9)) * time.Second, true
}

// Offset returns the position in the video of one line of a chat replay. ok is
// false when it has none.
func Offset(line []byte) (at time.Duration, ok bool) {
	var event struct {
		Replay struct {
			Offset string `json:"videoOffsetTimeMsec"`
		} `json:"replayChatItemAction"`
		Node *twitchComment `json:"node"`
	}
	if json.Unmarshal(line, &event) != nil {
		return 0, false
	}
	if event.Node != nil {
		return event.Node.offset()
	}
	milliseconds, err := strconv.ParseInt(event.Replay.Offset, 10, 64)
	return time.Duration(milliseconds) * time.Millisecond, err == nil
}
