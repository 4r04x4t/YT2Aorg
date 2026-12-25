package ports

import (
	"context"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ArchiveSearch is implemented by an archive that can look for many videos with
// few requests.
type ArchiveSearch interface {
	// FindMany looks for all infos at once and returns one hit for each of them, in
	// the same order. The search knows less than Find, and what was just uploaded
	// is not in it yet: only a hit with an item is certain. After an error the
	// remaining hits are Unsure.
	FindMany(ctx context.Context, infos []domain.Info) ([]ArchiveHit, error)
}

// ArchiveHit is what a search over many videos tells about one of them.
type ArchiveHit struct {
	// Item certainly holds the video with its media. It is nil when nothing is
	// proven. Its lists of files are empty.
	Item *domain.ExistingItem
	// Unsure means that Find may know more: the search found something that does
	// not settle it, or it did not answer.
	Unsure bool
}
