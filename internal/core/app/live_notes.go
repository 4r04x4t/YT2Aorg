package app

import (
	"fmt"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// describeItem returns the metadata of the item with what is proved about the
// recording. A direct recording of a Twitch stream says in the "notes" field,
// which archive.org shows to readers, that its beginning is missing. archive.org
// takes the metadata only with the first upload, so later gaps are not in it but
// in the file <ID>.recording.json.
func (r *liveRun) describeItem() domain.Metadata {
	metadata := r.state.Coverage.describe(r.metadata)
	if twitch.IsStream(r.info) {
		notes := []string{recordingNote(r.state.Coverage, r.info.ReleaseTimestamp, r.state.KeptTooLarge)}
		if r.chatWanted() {
			notes = append(notes, "There is no chat, because Twitch keeps it only together with a past broadcast.")
		}
		metadata.Set("notes", append(slices.Clone(metadata["notes"]), notes...)...)
	}
	return metadata
}

// recordingNote says what a direct recording holds. started is when the stream
// began, or 0. Exact times are given only when the recorder has proved them.
// tooLarge means that there is a past broadcast, but no room for it.
func recordingNote(coverage liveCoverage, started int64, tooLarge bool) string {
	reason := "because Twitch keeps no public past broadcast of it."
	if tooLarge {
		reason = "because the past broadcast was too large for the computer that recorded it."
	}
	from := coverage.FirstCapturedAt.UTC()
	note := "Recorded while it was live."
	if !coverage.FirstCapturedAt.IsZero() {
		note = "Recorded while it was live, from " + from.Format("2006-01-02 15:04") + " UTC."
	}
	if coverage.Known && coverage.FromStart {
		return note
	}
	began := time.Unix(started, 0).UTC()
	switch missing := from.Sub(began); {
	case started == 0:
		return note + " What was before is missing, " + reason
	case coverage.FirstCapturedAt.IsZero():
		return note + " The stream had begun at " + began.Format("2006-01-02 15:04") + " UTC; its beginning is missing, " + reason
	case missing < time.Minute:
		return note + " The first moments may be missing, " + reason
	default:
		at := began.Format("15:04")
		if began.Format(time.DateOnly) != from.Format(time.DateOnly) {
			at = began.Format("2006-01-02 15:04")
		}
		return fmt.Sprintf("%s The stream had begun at %s UTC; the first %s are missing, %s", note, at, inWords(missing), reason)
	}
}

// inWords writes a length in hours and minutes.
func inWords(length time.Duration) string {
	minutes := int(length.Round(time.Minute) / time.Minute)
	if minutes < 60 {
		return fmt.Sprintf("%d min", minutes)
	}
	return fmt.Sprintf("%d h %d min", minutes/60, minutes%60)
}
