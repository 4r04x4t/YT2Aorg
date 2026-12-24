package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	// chatCopies is the room that a chat replay needs as a multiple of its size:
	// it is downloaded and uploaded, and there is the page made of it.
	chatCopies = 3
	// The room begins with firstChatRoom and grows with the replay, so that a
	// normal one does not keep other videos waiting.
	minChatRoom   = 1_000_000
	firstChatRoom = 20_000_000
	// maxChatReplay ends an endless replay. A chat event takes about 1.2 kB
	// (measured), so this is a chat of about 400,000 events.
	maxChatReplay = 500_000_000
	// chatTail is the end of a chat replay in which the last event is looked for.
	chatTail = 1 << 20
)

// chat fetches the chat replay and renders it.
func (r *extrasRun) chat(ctx context.Context) {
	want := roomWanted{first: chatCopies * firstChatRoom, most: chatCopies * maxChatReplay,
		least: chatCopies * minChatRoom, copies: chatCopies}
	if r.res.Plan.Chat == domain.ChatMessagesAndAvatars {
		want.other = avatarRoom
	}
	raw, room, err := r.request(ctx, "chat", want, func(ctx context.Context, dir string) (string, error) {
		return r.a.Extras.Fetcher.ChatReplay(ctx, ports.ChatReplayRequest{
			Info: r.dl.Info, Dir: dir, Fetch: r.opts.Fetch, Timeout: r.a.Extras.timeout(),
		})
	})
	if ctx.Err() != nil {
		return
	}
	if raw.Path == "" {
		r.warn(ExtraChat, GapAll, orFailed(err))
		return
	}
	_, stem, nameErr := r.infoFile()
	report, readErr := chatReport(raw.Path, r.dl.Info)
	if broken := errors.Join(nameErr, readErr); broken != nil {
		r.warn(ExtraChat, GapAll, errors.Join(err, broken))
		return
	}
	if raw.Size == 0 && err != nil {
		r.warn(ExtraChat, GapAll, err)
		return
	}
	r.res.Extras.Chat = &report
	if raw.Size == 0 {
		return // nobody wrote anything
	}
	if err != nil {
		report.Incomplete = true
		r.warn(ExtraChat, GapPart, err)
	}
	raw.Name = stem + ".live_chat.json"
	// Now that its size is known, other videos can have the rest of the room.
	_ = room.resize(ctx, chatCopies*raw.Size+want.other)
	rendered := r.renderChat(ctx, raw, stem, room)
	r.dl.Files = append(append(slices.Clone(r.dl.Files), raw), rendered...)
	report.Page, report.Avatars = len(rendered) > 0, len(rendered) > 1
}

// renderChat returns the replay page and the pictures. The replay itself is
// worth archiving without them.
func (r *extrasRun) renderChat(ctx context.Context, raw domain.File, stem string, room *sideRoom) []domain.File {
	if r.a.Extras.Chat == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, r.a.Extras.timeout())
	defer cancel()
	pictures := &pictureFetcher{}
	rendered, missing, err := pictures.render(ctx, *r.a.Extras.Chat, raw, stem, r.res.Plan.Chat)
	r.charge(ctx, room, pictures.bytes)
	if err != nil {
		r.warn(ExtraChat, GapPage, err)
		return nil
	}
	r.warnAboutPage(rendered.Warnings, missing, pictures.ended)
	size := 2*raw.Size + pictures.bytes // downloaded, and the replay uploaded, too
	for _, file := range rendered.Files {
		size += file.Size
	}
	if err := room.fits(ctx, size); err != nil {
		r.warn(ExtraChat, GapPage, err)
		return nil
	}
	return rendered.Files
}

// warnAboutPage reports what the replay page lacks. problems are one for each of
// the missing pictures, after at most one other. ended says why no more pictures
// were requested, if so.
func (r *extrasRun) warnAboutPage(problems []error, missing int, ended error) {
	if len(problems) > missing {
		r.warn(ExtraChat, GapPart, problems[0])
	}
	if missing == 0 || len(problems) == 0 {
		return
	}
	reason := ended
	if reason == nil {
		reason = problems[len(problems)-1]
	}
	r.res.Warnings = append(r.res.Warnings, &ExtraWarning{Extra: ExtraChat, Gap: GapPictures, Pictures: missing, Err: reason})
}

// chatReport counts the events of a chat replay and says how far it reaches.
func chatReport(path string, info domain.Info) (domain.ChatReport, error) {
	report := domain.ChatReport{Length: time.Duration(info.Duration * float64(time.Second))}
	in, err := os.Open(path) // #nosec G304 -- file in our own work directory
	if err != nil {
		return report, fmt.Errorf("open chat replay: %w", err)
	}
	defer func() { _ = in.Close() }()
	var tail []byte
	buffer := make([]byte, chatTail)
	for {
		n, err := in.Read(buffer)
		report.Lines += bytes.Count(buffer[:n], []byte{'\n'})
		tail = append(tail, buffer[:n]...)
		tail = append(tail[:0], tail[max(len(tail)-chatTail, 0):]...)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return report, fmt.Errorf("read chat replay: %w", err)
		}
	}
	report.Last = lastOffset(tail)
	return report, nil
}

// lastOffset returns the position in the video of the last event in lines that
// has one. The first line may be cut off.
func lastOffset(lines []byte) time.Duration {
	for len(lines) > 0 {
		lines = bytes.TrimSuffix(lines, []byte{'\n'})
		start := bytes.LastIndexByte(lines, '\n') + 1
		var event struct {
			Replay struct {
				Offset string `json:"videoOffsetTimeMsec"`
			} `json:"replayChatItemAction"`
		}
		if json.Unmarshal(lines[start:], &event) == nil {
			if at, err := strconv.ParseInt(event.Replay.Offset, 10, 64); err == nil {
				return time.Duration(max(at, 0)) * time.Millisecond
			}
		}
		lines = lines[:start]
	}
	return 0
}
