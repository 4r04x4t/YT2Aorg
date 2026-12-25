// Package twitch knows how Twitch names its videos: which addresses and numbers
// belong together, and when Twitch deletes a past broadcast. The functions of this
// file ask nobody.
package twitch

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// The names of yt-dlp's extractors. A video is a past broadcast, a highlight or an
// upload; yt-dlp does not tell which.
const (
	ExtractorVideo  = "twitch:vod"
	ExtractorStream = "twitch:stream"
	ExtractorClip   = "twitch:clips"
)

// IsVideo reports a past broadcast, a highlight or an upload.
func IsVideo(info domain.Info) bool { return info.Extractor == ExtractorVideo }

// IsStream reports a stream that is recorded directly, because Twitch keeps no
// past broadcast of it.
func IsStream(info domain.Info) bool { return info.Extractor == ExtractorStream }

// FromHere reports whether yt-dlp read the video from Twitch.
func FromHere(extractor string) bool { return strings.HasPrefix(extractor, "twitch:") }

// ExtractorOf returns the name of the extractor that a listing names by its class
// ("TwitchVod"). ok is false when it is none of Twitch's videos.
func ExtractorOf(class string) (name string, ok bool) {
	switch class {
	case "TwitchVod":
		return ExtractorVideo, true
	case "TwitchClips":
		return ExtractorClip, true
	case "TwitchStream":
		return ExtractorStream, true
	}
	return "", false
}

// Broadcast is what the address of a stored file says about the stream.
type Broadcast struct {
	Login string
	// StreamID is the number that the stream had while it was running.
	StreamID  string
	StartedAt time.Time
}

// storage matches the directory of one broadcast: a hash, the channel, the number
// of the stream and its start.
var storage = regexp.MustCompile(`/[0-9a-f]{20}_([a-z0-9_]+)_(\d{6,20})_(\d{10})/`)

// BroadcastOf reads the address of a preview picture or a playlist.
func BroadcastOf(address string) (found Broadcast, ok bool) {
	part := storage.FindStringSubmatch(address)
	if part == nil {
		return Broadcast{}, false
	}
	seconds, err := strconv.ParseInt(part[3], 10, 64)
	if err != nil {
		return Broadcast{}, false
	}
	return Broadcast{Login: part[1], StreamID: part[2], StartedAt: time.Unix(seconds, 0).UTC()}, true
}

// StillRunning reports whether a preview picture is the one that Twitch shows for
// a past broadcast that is still being written.
func StillRunning(picture string) bool { return strings.Contains(picture, "/404_processing_") }

// BroadcastOfInfo returns the stream behind the metadata of a video or a running
// stream. Fields that yt-dlp does not tell stay empty.
func BroadcastOfInfo(info domain.Info) Broadcast {
	var raw struct {
		Login      string  `json:"uploader_id"`
		Timestamp  float64 `json:"timestamp"`
		URL        string  `json:"url"`
		Thumbnail  string  `json:"thumbnail"`
		Thumbnails []struct {
			URL string `json:"url"`
		} `json:"thumbnails"`
		Formats []struct {
			URL string `json:"url"`
		} `json:"formats"`
	}
	// A field of an unexpected type counts as not there.
	_ = json.Unmarshal(info.Raw, &raw)
	result := Broadcast{Login: raw.Login}
	if raw.Timestamp > 0 {
		result.StartedAt = time.Unix(int64(raw.Timestamp), 0).UTC()
	}
	if IsStream(info) {
		result.StreamID = info.ID
		return result
	}
	addresses := []string{raw.Thumbnail, raw.URL}
	for _, picture := range raw.Thumbnails {
		addresses = append(addresses, picture.URL)
	}
	for _, format := range raw.Formats {
		addresses = append(addresses, format.URL)
	}
	// A highlight is a part of a stream and not the stream itself.
	if slices.ContainsFunc(addresses, func(address string) bool { return strings.Contains(address, "/highlight-") }) {
		return result
	}
	for _, address := range addresses {
		// A video that was made much later than the stream began is a part of it, too,
		// whatever its file is called: it must not count as a copy of the stream.
		if found, ok := BroadcastOf(address); ok &&
			(result.StartedAt.IsZero() || result.StartedAt.Sub(found.StartedAt).Abs() < publishLag) {
			return found
		}
	}
	return result
}

const (
	// publishLag is how much later than its stream a past broadcast may be dated.
	// Real ones were seconds apart (December 2026).
	publishLag = time.Hour
	// endGrace is how long the end of a broadcast has to be ago.
	endGrace = 15 * time.Minute
)

// StillGrowing reports a past broadcast that ends so close to now that it may
// still be written, whatever else Twitch says about it. yt-dlp would take the part
// that is there for the whole and report no error.
func StillGrowing(started time.Time, length time.Duration, now time.Time) bool {
	return !started.IsZero() && length > 0 && now.Sub(started.Add(length)) < endGrace
}

// Deletion says when Twitch deletes a past broadcast. Both times are equal when
// the date is known, and zero when nothing can be said.
type Deletion struct{ Earliest, Latest time.Time }

const (
	day = 24 * time.Hour
	// longestKept is how long Twitch keeps past broadcasts at most.
	longestKept = 60 * day
	// lateDeletion is how much longer than promised one may still be there.
	lateDeletion = day
)

// DeletionOf returns when Twitch deletes the past broadcast of a stream that
// started then. Twitch keeps them for 7, 14 or 60 days, depending on the account
// (help.twitch.tv, December 2026), and does not say which. oldest is the start of
// the oldest past broadcast that the channel still shows, or zero: a channel with
// one of 20 days keeps them for 60.
func DeletionOf(started, oldest, now time.Time) Deletion {
	if started.IsZero() {
		return Deletion{}
	}
	age := now.Sub(started)
	if !oldest.IsZero() {
		age = max(age, now.Sub(oldest))
	}
	for _, kept := range []time.Duration{7 * day, 14 * day, longestKept} {
		if age < kept+lateDeletion {
			return Deletion{Earliest: started.Add(kept), Latest: started.Add(longestKept)}
		}
	}
	return Deletion{} // nothing that Twitch deletes by itself gets this old
}
