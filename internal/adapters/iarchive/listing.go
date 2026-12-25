package iarchive

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// itemMetadata is the part of a Metadata API document the client uses.
type itemMetadata struct {
	Files    []iaFile `json:"files"`
	Metadata struct {
		OriginalURL json.RawMessage `json:"originalurl"`
		Collection  json.RawMessage `json:"collection"`
	} `json:"metadata"`
}

// iaFile is one entry of an item's file list.
type iaFile struct {
	Name   string    `json:"name"`
	Size   flexInt64 `json:"size"`
	MD5    string    `json:"md5"`
	Format string    `json:"format"`
	// Source is "original", "derivative" or "metadata".
	Source string `json:"source"`
}

// flexInt64 tracks whether archive.org supplied a number or a string size.
type flexInt64 struct {
	value int64
	known bool
}

// UnmarshalJSON accepts 12, "12", "" and null.
func (n *flexInt64) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*n = flexInt64{}
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("size %s: %w", b, err)
	}
	*n = flexInt64{value: v, known: true}
	return nil
}

// isMediaFormat reports whether an archive.org format name is video or audio.
func isMediaFormat(format string) bool {
	format = strings.ToLower(format)
	for _, mf := range []string{
		"mpeg", "h.264", "h.265", "webm", "matroska", "quicktime", "mp3", "ogg", "flac",
		"opus", "aac", "wave", "avi", "flash video", "windows media", "mp4",
	} {
		if strings.Contains(format, mf) {
			return true
		}
	}
	return false
}

// hasMedia reports whether any file is a video or audio file, by extension
// or by archive.org's format name.
func (m itemMetadata) hasMedia() bool {
	for _, f := range m.Files {
		if domain.IsMediaFile(f.Name) || isMediaFormat(f.Format) {
			return true
		}
	}
	return false
}

// collections returns the collections of the item. An answer in another form
// tells nothing about them, and that is no reason to distrust the rest.
func (m itemMetadata) collections() []string {
	names, err := stringOrList(m.Metadata.Collection)
	if err != nil {
		return nil
	}
	return names
}

// originals returns the files of item id that somebody uploaded.
func (m itemMetadata) originals(id string) []domain.ArchivedFile {
	var files []domain.ArchivedFile
	for _, file := range m.Files {
		if file.madeByArchive(id) {
			continue
		}
		original := domain.ArchivedFile{Name: file.Name, Size: file.Size.value, MD5: file.MD5}
		if !file.Size.known {
			original.MD5 = ""
		}
		files = append(files, original)
	}
	return files
}

// madeByArchive reports whether the archive itself added the file to item id:
// files it derived from the uploaded ones, and its own records. The records
// are listed by name, because most of them have the source "original" like an
// uploaded file.
func (f iaFile) madeByArchive(id string) bool {
	if f.Source == "derivative" || f.Source == "metadata" {
		return true
	}
	switch f.Name {
	case "__ia_thumb.jpg",
		id + "_meta.xml",
		id + "_files.xml",
		id + "_meta.sqlite",
		id + "_reviews.xml",
		id + "_rules.conf",
		id + "_archive.torrent":
		return true
	}
	return false
}
