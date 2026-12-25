package twitchchat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	// maxKnown is how many of the last messages are recognised when they come again.
	// Pages overlap by less than one page, which has about 60.
	maxKnown = 2_000
	// maxIdlePages without a new message in a row mean that the chat does not go on.
	maxIdlePages = 100
	// maxJumpBack is how many seconds a message may be older than one before it.
	maxJumpBack = 60
	// maxLine is the longest line that a file to be continued may have.
	maxLine = maxAnswer
)

// replay writes a chat to its file and knows how far it has come.
type replay struct {
	file *os.File
	// size is how many bytes the file has.
	size int64
	// known are the last messages, and last and latest the second of the last one
	// and the highest second so far.
	known        recent
	last, latest int
	// gap means that messages may be missing between two pages.
	gap bool
	// idle counts the last pages without a new message, and seen are the cursors that
	// were used. noCursors means that the site refuses them.
	idle      int
	seen      map[string]bool
	noCursors bool
}

// message is the part of a message that decides where the chat goes on.
type message struct {
	Cursor string `json:"cursor"`
	Node   struct {
		ID     string   `json:"id"`
		Second *float64 `json:"contentOffsetSeconds"`
	} `json:"node"`
}

// key identifies the message in line. Twitch gives every one an ID.
func (m message) key(line []byte) string {
	if m.Node.ID == "" {
		return string(line)
	}
	return m.Node.ID
}

// second is the position in the video in whole seconds. A message that has none
// counts as sent together with the one before it.
func (m message) second(before int) int {
	if m.Node.Second == nil {
		return before
	}
	return int(min(max(*m.Node.Second, 0), 1e9))
}

// fetch reads the chat from where the file ends up to its last page. What has
// arrived is in the file before the next page is asked for.
func (r *replay) fetch(ctx context.Context, from *site) error {
	at := position{second: r.last}
	for first := true; ; first = false {
		if !first {
			if err := from.wait(ctx, pagePause); err != nil {
				return err
			}
		}
		found, err := from.page(ctx, at)
		if errors.Is(err, ErrRefused) && at.cursor != "" {
			// Twitch refuses cursors now and then. A second leads to the same place.
			at, r.noCursors = position{second: r.last}, true
			continue
		}
		if err != nil {
			return err
		}
		fresh, cursor, err := r.add(found, at)
		if err != nil {
			return err
		}
		if !found.more {
			return r.end()
		}
		if at, err = r.next(at, fresh, cursor); err != nil {
			return err
		}
	}
}

// next returns the place to go on from after a page with fresh new messages whose
// last message has the cursor. It fails when the site does not get any further.
func (r *replay) next(at position, fresh int, cursor string) (position, error) {
	r.idle++
	if fresh > 0 {
		r.idle = 0
	}
	switch {
	case r.idle > maxIdlePages:
		return at, fmt.Errorf("%w: the chat does not go on after second %d", domain.ErrIncompleteDownload, r.last)
	case !r.noCursors && cursor != "":
		if r.seen[cursor] {
			return at, fmt.Errorf("%w: the site sends the same page of the chat again", domain.ErrIncompleteDownload)
		}
		r.seen[cursor] = true
		return position{cursor: cursor}, nil
	case fresh > 0 || at.cursor != "":
		return position{second: r.last}, nil
	}
	return position{second: max(at.second, r.last) + 1}, nil
}

func (r *replay) end() error {
	if r.gap {
		return ErrGap
	}
	return nil
}

// add writes the messages of a page that are not in the file yet. It returns how
// many they are and the cursor of the page's last message.
func (r *replay) add(found page, at position) (fresh int, cursor string, err error) {
	var lines bytes.Buffer
	// A page that was asked for by its second begins before that second or with it,
	// so it repeats a message that is known. If not, there are others in between.
	connected := at.cursor != "" || r.known.empty()
	for _, edge := range found.edges {
		start := lines.Len()
		if err = json.Compact(&lines, edge); err != nil {
			err = fmt.Errorf("%w: unreadable message: %v", domain.ErrIncompleteDownload, err)
			break
		}
		var next message
		if err = json.Unmarshal(edge, &next); err != nil {
			lines.Truncate(start)
			err = fmt.Errorf("%w: unreadable message: %v", domain.ErrIncompleteDownload, err)
			break
		}
		cursor = next.Cursor
		key, second := next.key(lines.Bytes()[start:]), next.second(r.last)
		if r.known.has(key) {
			lines.Truncate(start)
			connected = true
			continue
		}
		if second < r.latest-maxJumpBack {
			lines.Truncate(start)
			err = fmt.Errorf("%w: the chat jumps back from second %d to %d", domain.ErrIncompleteDownload, r.latest, second)
			break
		}
		lines.WriteByte('\n')
		r.gap = r.gap || !connected
		connected = true
		r.known.add(key)
		r.last, r.latest = second, max(r.latest, second)
		fresh++
	}
	written, writeErr := r.file.Write(lines.Bytes())
	r.size += int64(written)
	if writeErr != nil {
		return fresh, cursor, errors.Join(err, fmt.Errorf("save chat: %w", writeErr))
	}
	return fresh, cursor, err
}

// openReplay opens the file for a chat. When it already holds a part of it, the
// chat goes on after the last complete line.
func openReplay(path string) (*replay, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- file in our own work directory
	if err != nil {
		return nil, fmt.Errorf("create chat file: %w", err)
	}
	r := &replay{file: file, seen: map[string]bool{}}
	if err := r.catchUp(); err != nil {
		return nil, errors.Join(fmt.Errorf("continue chat: %w", err), file.Close())
	}
	return r, nil
}

// catchUp reads the messages in the file and cuts off what is not complete.
func (r *replay) catchUp() error {
	lines := bufio.NewReaderSize(r.file, 64<<10)
	for {
		line, err := lines.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		var next message
		if err != nil || len(line) > maxLine || json.Unmarshal(line, &next) != nil {
			break
		}
		r.known.add(next.key(bytes.TrimSuffix(line, []byte{'\n'})))
		r.last = next.second(r.last)
		r.latest = max(r.latest, r.last)
		r.size += int64(len(line))
	}
	if err := r.file.Truncate(r.size); err != nil {
		return err
	}
	_, err := r.file.Seek(r.size, io.SeekStart)
	return err
}

// recent remembers the last maxKnown messages.
type recent struct {
	keys map[string]bool
	ring []string
	next int
}

func (r *recent) empty() bool         { return len(r.keys) == 0 }
func (r *recent) has(key string) bool { return r.keys[key] }

func (r *recent) add(key string) {
	if r.keys == nil {
		r.keys = make(map[string]bool, maxKnown)
	}
	if len(r.ring) < maxKnown {
		r.ring = append(r.ring, key)
	} else {
		delete(r.keys, r.ring[r.next])
		r.ring[r.next] = key
		r.next = (r.next + 1) % maxKnown
	}
	r.keys[key] = true
}
