package wire

import (
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/metadata"
)

// items implements app.ItemFactory with tubeup-compatible metadata.
type items struct {
	scanner string
	now     func() time.Time
}

// Identifier implements app.ItemFactory.
func (it items) Identifier(info domain.Info) string { return metadata.Identifier(info) }

// Metadata implements app.ItemFactory.
func (it items) Metadata(info domain.Info, collection string, custom map[string][]string) domain.Metadata {
	return metadata.Build(info, metadata.BuildOptions{
		Collection: collection,
		Custom:     custom,
		Scanner:    it.scanner,
		Today:      it.now(),
	})
}

// Scrub implements app.ItemFactory.
func (it items) Scrub(raw []byte) ([]byte, error) { return metadata.Scrub(raw) }
