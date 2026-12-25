package iarchive

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// One search asks for this many videos at most. The query travels in the
	// address, and servers refuse addresses of more than about 8 kB.
	manyVideos     = 100
	manyQueryBytes = 6000
	// manyRows is enough for several items of every video.
	manyRows = 1000
	// manyPause is the pause between two searches of one call.
	manyPause = time.Second
)

var _ ports.ArchiveSearch = (*Client)(nil)

// FindMany implements ports.ArchiveSearch with one search for up to a hundred
// videos. A hit counts by the rules of Find: the item has the identifier of the
// video, or its originalurl proves that it is this video, and it holds media.
// The search index lists the formats of an item's files under the names that the
// Metadata API uses, too.
func (c *Client) FindMany(ctx context.Context, infos []domain.Info) ([]ports.ArchiveHit, error) {
	hits := make([]ports.ArchiveHit, len(infos))
	for i := range hits {
		hits[i].Unsure = true
	}
	if c.identifier == nil {
		return hits, ErrNoIdentifier
	}
	for start := 0; start < len(infos); {
		if start > 0 {
			if err := c.sleep(ctx, manyPause); err != nil {
				return hits, err
			}
		}
		query, count := c.manyQuery(infos[start:])
		if query != "" {
			if err := c.searchMany(ctx, query, infos[start:start+count], hits[start:start+count]); err != nil {
				return hits, err
			}
		}
		start += count
	}
	return hits, nil
}

// manyQuery returns the query for as many of the infos as fit into one search, at
// least one.
func (c *Client) manyQuery(infos []domain.Info) (query string, count int) {
	var identifiers, sources []string
	size := 0
	for _, info := range infos[:min(len(infos), manyVideos)] {
		identifier, source := c.manyPhrases(info)
		for _, phrase := range []string{identifier, source} {
			size += len(url.QueryEscape(phrase)) + len("+OR+")
		}
		if count > 0 && size > manyQueryBytes {
			break
		}
		if identifier != "" {
			identifiers = append(identifiers, identifier)
		}
		if source != "" {
			sources = append(sources, source)
		}
		count++
	}
	var fields []string
	if len(identifiers) > 0 {
		fields = append(fields, "identifier:("+strings.Join(identifiers, " OR ")+")")
	}
	if len(sources) > 0 {
		fields = append(fields, "originalurl:("+strings.Join(sources, " OR ")+")")
	}
	return strings.Join(fields, " OR "), count
}

// manyPhrases returns what to look for in the identifiers and in the original
// addresses for one video. The ID of a YouTube video says enough; elsewhere a
// short number would find thousands of unrelated items.
func (c *Client) manyPhrases(info domain.Info) (identifier, source string) {
	if id := c.identifier(info); id != "" {
		identifier = `"` + escapePhrase(id) + `"`
	}
	source = info.WebpageURL
	if siteOf(source) == "youtube.com" && info.ID != "" {
		source = info.ID
	}
	if source != "" {
		source = `"` + escapePhrase(source) + `"`
	}
	return identifier, source
}

type manyDocument struct {
	searchDocument
	Format json.RawMessage `json:"format"`
}

// searchMany fills hits, which belong to infos.
func (c *Client) searchMany(ctx context.Context, query string, infos []domain.Info, hits []ports.ArchiveHit) error {
	q := url.Values{
		"q":      {query},
		"fl[]":   {"identifier", "originalurl", "format"},
		"sort[]": {"identifier asc"},
		"rows":   {strconv.Itoa(manyRows)},
		"page":   {"1"},
		"output": {"json"},
	}
	address := q.Encode()
	body, err := c.getJSON(ctx, c.archiveURL+"/advancedsearch.php?"+address)
	if err != nil {
		// The query names a hundred videos, which would fill the log.
		return &redactedError{msg: strings.ReplaceAll(err.Error(), address, "…"), err: err}
	}
	docs, total, err := c.parseMany(body)
	if err != nil {
		return err
	}
	for i, info := range infos {
		hits[i] = c.hitFor(info, docs)
		// What did not fit into the answer may concern any of the videos.
		hits[i].Unsure = hits[i].Item == nil && (hits[i].Unsure || total != len(docs))
	}
	return nil
}

func (c *Client) parseMany(body []byte) (docs []manyDocument, total int, err error) {
	var res struct {
		Error    string `json:"error"`
		Response *struct {
			NumFound *int            `json:"numFound"`
			Docs     *[]manyDocument `json:"docs"`
		} `json:"response"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, 0, fmt.Errorf("%w: %w", ErrSearch, err)
	}
	if res.Error != "" {
		return nil, 0, fmt.Errorf("%w: %s", ErrSearch, c.redact(res.Error))
	}
	if res.Response == nil || res.Response.NumFound == nil || res.Response.Docs == nil {
		return nil, 0, fmt.Errorf("%w: answer has no result count or documents", ErrSearch)
	}
	return *res.Response.Docs, *res.Response.NumFound, nil
}

// hitFor looks for one video in the documents that a search for several returned.
func (c *Client) hitFor(info domain.Info, docs []manyDocument) ports.ArchiveHit {
	var hit ports.ArchiveHit
	for _, doc := range docs {
		var item itemMetadata
		item.Metadata.OriginalURL = doc.OriginalURL
		sources := item.sources()
		same, maybe := c.sameVideo(doc.Identifier, sources, info, item)
		hit.Unsure = hit.Unsure || maybe || same
		if !same || !hasMediaFormat(doc.Format) || maybeRecordingPart(doc.Format) {
			continue
		}
		found := domain.ExistingItem{
			Identifier: doc.Identifier, URL: c.archiveURL + "/details/" + doc.Identifier, HasMedia: true, Sources: sources,
		}
		if doc.Identifier == c.identifier(info) {
			return ports.ArchiveHit{Item: &found} // the item that Find would name
		}
		if hit.Item == nil {
			hit.Item = &found
		}
	}
	return hit
}

// sameVideo reports whether an item holds the video of info, or may do so.
func (c *Client) sameVideo(identifier string, sources []string, info domain.Info, item itemMetadata) (same, maybe bool) {
	if identifier == "" {
		return false, false
	}
	if identifier == c.identifier(info) {
		return item.takenByOther(identifier, info) == "", false
	}
	for _, source := range sources {
		match, uncertain := matchesVideo(source, info)
		if match {
			return true, false
		}
		maybe = maybe || uncertain
	}
	return false, maybe
}

// maybeRecordingPart reports formats that a live recording has while it is unfinished:
// its segments, and no info.json yet. Only the names of the files tell.
func maybeRecordingPart(raw json.RawMessage) bool {
	formats, err := stringOrList(raw)
	return err == nil && slices.Contains(formats, "Matroska") && !slices.Contains(formats, "JSON")
}

// hasMediaFormat reports whether the formats of an item include video or audio.
func hasMediaFormat(raw json.RawMessage) bool {
	formats, err := stringOrList(raw)
	return err == nil && slices.ContainsFunc(formats, isMediaFormat)
}
