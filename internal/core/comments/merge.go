package comments

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Merge writes the info.json document info to w with a "comments" list, taken
// from lines that Clean wrote. The result is what yt-dlp writes itself: the
// comment_count is the number of comments in the list. When some are missing it
// stays the number the page announced, so that the document tells how many of
// how many it holds; without a usable number it is left out.
func Merge(w io.Writer, info []byte, lines io.Reader, report domain.CommentsReport) error {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(info, &doc); err != nil {
		return fmt.Errorf("%w: %v", domain.ErrInvalidInfo, err)
	}
	if doc == nil {
		return fmt.Errorf("%w: info.json is empty", domain.ErrInvalidInfo)
	}
	switch {
	case report.Cut == domain.CutNone:
		doc["comment_count"] = json.RawMessage(strconv.Itoa(report.Count))
	case report.Total <= report.Count:
		delete(doc, "comment_count")
	}
	doc["comments"] = nil
	out := bufio.NewWriter(w)
	separator := "{"
	for _, key := range slices.Sorted(maps.Keys(doc)) {
		name, err := json.Marshal(key)
		if err != nil {
			return fmt.Errorf("%w: %v", domain.ErrInvalidInfo, err)
		}
		_, _ = out.WriteString(separator) // a bufio.Writer reports errors when it is flushed
		_, _ = out.Write(name)
		_ = out.WriteByte(':')
		separator = ","
		if key != "comments" {
			_, _ = out.Write(doc[key])
			continue
		}
		if err := writeList(out, lines); err != nil {
			return err
		}
	}
	_ = out.WriteByte('}')
	if err := out.Flush(); err != nil {
		return fmt.Errorf("write info.json: %w", err)
	}
	return nil
}

// writeList turns lines of JSON into a JSON list.
func writeList(out *bufio.Writer, lines io.Reader) error {
	_ = out.WriteByte('[')
	in := bufio.NewReader(lines)
	first, lineStart := true, true
	for {
		part, err := in.ReadSlice('\n')
		if len(part) > 0 {
			if lineStart && !first {
				_ = out.WriteByte(',')
			}
			first, lineStart = false, part[len(part)-1] == '\n'
			if lineStart {
				part = part[:len(part)-1]
			}
			if _, err := out.Write(part); err != nil {
				return fmt.Errorf("write info.json: %w", err)
			}
		}
		switch {
		case errors.Is(err, io.EOF):
			_ = out.WriteByte(']')
			return nil
		case err != nil && !errors.Is(err, bufio.ErrBufferFull):
			return fmt.Errorf("read comments: %w", err)
		}
	}
}
