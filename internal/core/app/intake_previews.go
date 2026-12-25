package app

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Reserve claims one of the previews the actor may have open. It is called
// before the lookup, and ends with Keep or Release.
func (i *Intake) Reserve(actor Actor) error {
	if err := actor.check(); err != nil {
		return err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.pruneLocked(i.now())
	pending := i.reservations[actor.UserID()]
	for _, preview := range i.previews {
		if preview.UserID == actor.UserID() {
			pending++
		}
	}
	if pending >= i.Bounds().Previews {
		return ErrPreviewLimit
	}
	if i.reservations == nil {
		i.reservations = make(map[int64]int)
	}
	i.reservations[actor.UserID()]++
	return nil
}

// Release gives a reservation back.
func (i *Intake) Release(actor Actor) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.releaseLocked(actor.UserID())
}

func (i *Intake) releaseLocked(userID int64) {
	if i.reservations[userID] <= 1 {
		delete(i.reservations, userID)
		return
	}
	i.reservations[userID]--
}

// Keep stores a preview, so that it can be archived with its token, and uses up
// the reservation of its owner.
func (i *Intake) Keep(preview *Preview) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.previews == nil {
		i.previews = make(map[string]*Preview)
	}
	i.previews[preview.Token] = preview
	i.releaseLocked(preview.UserID)
}

// Preview returns a copy of a kept preview. The error is ErrPreviewFinished for
// one that was archived or discarded, and ErrPreviewExpired for all others.
func (i *Intake) Preview(actor Actor, token string) (*Preview, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	preview, err := i.previewLocked(actor, token)
	if err != nil {
		return nil, err
	}
	return preview.clone(), nil
}

func (i *Intake) previewLocked(actor Actor, token string) (*Preview, error) {
	i.pruneLocked(i.now())
	preview := i.previews[token]
	if preview != nil && actor.valid && preview.UserID == actor.UserID() {
		return preview, nil
	}
	if _, finished := i.finished[token]; finished {
		return nil, ErrPreviewFinished
	}
	return nil, ErrPreviewExpired
}

// ChangePreview applies change to the options of a kept preview and returns a
// copy of the result.
func (i *Intake) ChangePreview(actor Actor, token string, change func(*domain.JobOptions)) (*Preview, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	preview, err := i.previewLocked(actor, token)
	if err != nil {
		return nil, err
	}
	change(&preview.Options)
	return preview.clone(), nil
}

// Discard ends a preview without archiving it.
func (i *Intake) Discard(actor Actor, token string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if _, err := i.previewLocked(actor, token); err != nil {
		return err
	}
	i.finishLocked(token)
	return nil
}

// Drop forgets a preview that was never shown.
func (i *Intake) Drop(token string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	delete(i.previews, token)
}

// Open reports whether a preview is still kept.
func (i *Intake) Open(token string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.pruneLocked(i.now())
	return i.previews[token] != nil
}

// claim returns the preview when the caller may archive it. Only the first of
// several quick clicks may; a failed attempt gives the claim back with unclaim.
func (i *Intake) claim(actor Actor, token string) (*Preview, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	preview, err := i.previewLocked(actor, token)
	if err != nil {
		return nil, err
	}
	if preview.archiving {
		return nil, ErrPreviewBusy
	}
	preview.archiving = true
	return preview.clone(), nil
}

func (i *Intake) unclaim(token string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if preview := i.previews[token]; preview != nil {
		preview.archiving = false
	}
}

func (i *Intake) finish(token string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.finishLocked(token)
}

func (i *Intake) finishLocked(token string) {
	if i.finished == nil {
		i.finished = make(map[string]time.Time)
	}
	i.finished[token] = i.now()
	delete(i.previews, token)
}

func (i *Intake) pruneLocked(now time.Time) {
	ttl := i.Bounds().PreviewTTL
	for token, preview := range i.previews {
		if !preview.CreatedAt.IsZero() && !now.Before(preview.CreatedAt.Add(ttl)) {
			delete(i.previews, token)
		}
	}
	for token, at := range i.finished {
		if !now.Before(at.Add(ttl)) {
			delete(i.finished, token)
		}
	}
}

func (p *Preview) clone() *Preview {
	copied := *p
	copied.Entries = append([]ports.Entry(nil), p.Entries...)
	copied.Videos = maps.Clone(p.Videos)
	copied.Options = cloneJobOptions(p.Options)
	return &copied
}

// randomToken returns size random bytes as hexadecimal digits.
func randomToken(size int) (string, error) {
	random := make([]byte, size)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("generate a random token: %w", err)
	}
	return hex.EncodeToString(random), nil
}
