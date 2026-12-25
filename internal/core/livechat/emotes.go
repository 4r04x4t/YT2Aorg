package livechat

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html/template"
	"maps"
	"regexp"
	"slices"
)

const (
	defaultMaxEmotes     = 1_000
	defaultMaxEmoteTotal = 8 << 20
	// emoteStyle is part of a page only when it has emotes.
	emoteStyle template.CSS = ".emote{display:inline-block;width:1.75rem;height:1.75rem;vertical-align:middle;background:center/contain no-repeat}"
)

// emoteID matches the IDs of Twitch's emotes, which become part of an address and
// of a file name.
var emoteID = regexp.MustCompile(`^[A-Za-z0-9_]{1,80}$`)

// Part is a piece of a message.
type Part struct {
	// Text is what was written, for an emote its name.
	Text string
	// Emote is the ID of the emote's picture, "" for plain text.
	Emote string
}

// emoteURL returns the address of the small picture, which does not move.
func emoteURL(id string) string {
	return "https://static-cdn.jtvnw.net/emoticons/v2/" + id + "/static/dark/1.0"
}

// emoteSet holds the picture of each emote once. index maps the ID to the position
// of the picture, which also names its CSS class.
type emoteSet struct {
	images []avatarImage
	index  map[string]int
}

func (s emoteSet) class(index int) string { return fmt.Sprintf("e%d", index) }

// viewPart is a piece of a message on the page.
type viewPart struct {
	Text string
	// Emote is the CSS class of the picture, "" for text.
	Emote string
}

// parts returns the pieces of a message, or nil when none of them has a picture
// and the text says it all.
func (s emoteSet) parts(message Message) []viewPart {
	var parts []viewPart
	pictures := false
	for _, part := range message.Parts {
		view := viewPart{Text: part.Text}
		if index, ok := s.index[part.Emote]; ok {
			view.Emote, pictures = s.class(index), true
		}
		parts = append(parts, view)
	}
	if !pictures {
		return nil
	}
	return parts
}

// countEmotes adds the emotes of a message to used.
func countEmotes(used map[string]int, message Message) {
	for _, part := range message.Parts {
		if part.Emote != "" {
			used[part.Emote]++
		}
	}
}

// fetchEmotes fetches the pictures of the emotes, the most used ones first.
func (p Processor) fetchEmotes(ctx context.Context, used map[string]int) (emoteSet, []error) {
	set := emoteSet{index: make(map[string]int)}
	if len(used) == 0 {
		return set, nil
	}
	if p.AvatarFetcher == nil {
		return set, []error{errors.New("chat emote fetcher is not configured")}
	}
	maxCount := positiveOr(p.MaxEmotes, defaultMaxEmotes)
	maxFile, maxTotal := positiveOr(p.MaxAvatarFile, defaultMaxAvatarFile), positiveOr(p.MaxEmoteTotal, defaultMaxEmoteTotal)
	var (
		total    int64
		warnings []error
	)
	for _, id := range slices.SortedFunc(maps.Keys(used), func(a, b string) int {
		return cmp.Or(cmp.Compare(used[b], used[a]), cmp.Compare(a, b))
	}) {
		if len(set.images) >= maxCount {
			warnings = append(warnings, errors.New("chat emote count limit reached"))
			break
		}
		image, err := p.fetchPicture(ctx, "emote "+id, emoteURL(id), total, maxFile, maxTotal)
		if err != nil {
			warnings = append(warnings, err)
			continue
		}
		image.author = id
		set.index[id] = len(set.images)
		set.images = append(set.images, image)
		total += int64(len(image.data))
	}
	return set, warnings
}

func positiveOr[T int | int64](value, fallback T) T {
	if value > 0 {
		return value
	}
	return fallback
}

func emoteName(id, extension string) string { return "emote-" + id + "." + extension }
