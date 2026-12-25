package iarchive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// handOver watches one attempt to send a file. Before the connection gets the last
// bytes, it tells the caller of the upload: from then on the archive may have the
// whole file, even if this program is killed at the next moment.
//
// The transport reads the file in a goroutine of its own and may go on with that when the
// attempt is over. Nothing is told any more then. After an early answer the rest may still
// be sent, because the answer counts. Without an answer nothing may follow: nobody would
// know that the archive got the last bytes.
type handOver struct {
	note func() error

	mu   sync.Mutex
	left int64
	// whole is set when the caller knows, and err when it could not note it.
	whole bool
	err   error
	// answered and abandoned say how the attempt ended.
	answered, abandoned bool
}

// read counts n bytes that the connection is about to get. After an error it must
// not get them.
func (h *handOver) read(n int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.left -= int64(n)
	switch {
	case h.left > 0 || h.whole || h.answered:
		return nil
	case h.abandoned:
		return errAbandoned
	}
	h.err = h.note()
	h.whole = h.err == nil
	return h.err
}

// errAbandoned ends the reading of a file whose attempt is over.
var errAbandoned = errors.New("the attempt to send this file is over")

// end finishes the attempt and reports whether the connection got the whole file. It
// waits for a note that is just being made.
func (h *handOver) end(answered bool) (whole bool, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.answered, h.abandoned = answered, !answered
	return h.whole, h.err
}

// handOverReader is the body of an attempt.
type handOverReader struct {
	io.Reader
	*handOver
}

// Read implements io.Reader.
func (r handOverReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if noteErr := r.read(n); noteErr != nil {
		return 0, noteErr
	}
	return n, err
}

// watch begins to watch a new attempt, when the caller of the upload wants to know.
func (s *fileSend) watch(ctx context.Context) {
	s.handed = nil
	if s.steps.HandOver == nil {
		return
	}
	s.handed = &handOver{left: s.file.size, note: func() error { return s.noteHandOver(ctx) }}
}

// noteHandOver tells the caller that the last bytes come next. An upload that is being
// stopped does not get that far: then it is known that the archive lacks them.
func (s *fileSend) noteHandOver(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.c.held(ctx); err != nil {
		return err
	}
	if err := s.steps.HandOver(ctx); err != nil {
		return fmt.Errorf("note that %s is sent: %w", s.file.Name, err)
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, s.steps.TurnDown(ctx))
	}
	return nil
}

// settle ends an attempt and decides what it means for a file that the archive may have
// whole. Success is noted by the caller. Any other answer says that it does not have it. Without one nobody knows,
// so the file must not be sent again: the error is domain.ErrUploadUnanswered.
func (s *fileSend) settle(ctx context.Context, failed failure) error {
	if s.handed == nil {
		return nil
	}
	whole, err := s.handed.end(failed.status != 0)
	switch {
	case failed.status/100 == 2:
		return nil
	case err != nil:
		return err
	case !whole:
		return nil
	case unanswered(failed):
		return fmt.Errorf("%w: %w", domain.ErrUploadUnanswered, failed.err)
	}
	if err := s.steps.TurnDown(ctx); err != nil {
		return errors.Join(fmt.Errorf("note that %s was turned down: %w", s.file.Name, err), failed.err)
	}
	return nil
}

// unanswered reports a failure that does not tell what the archive did: no answer
// arrived, or a gateway in front of the archive says that it got none. A spam
// verdict is an answer, whatever its status is.
func unanswered(failed failure) bool {
	switch failed.status {
	case 0, http.StatusBadGateway, http.StatusGatewayTimeout:
		return !failed.spam
	}
	return false
}
