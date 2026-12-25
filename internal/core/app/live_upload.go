package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// liveListingTime is how long archive.org may take to list a file it accepted.
// After that the job stops and leaves the file to its user.
const liveListingTime = 12 * time.Hour

var (
	errLiveUnlisted = errors.New("archive.org accepted the file but does not list it yet")
	errLiveLater    = errors.New("the next segment is due; the remaining ones are uploaded with it")
)

// publishAllowed uploads the segments that wait in the ledger and may be
// published, in stream order. A local file is deleted only after the archive
// lists it with the same content and the ledger says so.
func (r *liveRun) publishAllowed(ctx context.Context) error {
	if err := r.sendable(ctx); err != nil {
		return err
	}
	waiting, failed := r.publishable(ctx)
	if err := r.handOverFirst(ctx, len(waiting)); err != nil {
		return errors.Join(failed, err)
	}
	var sent, earlier []domain.LiveSegment
	for index, segment := range waiting {
		if index > 0 && r.late(0) {
			failed = errors.Join(failed, errLiveLater)
			break
		}
		known := r.onlyLooks(segment.Name)
		item := r.segmentItem(segment)
		present, err := r.send(ctx, fmt.Sprintf("publish live segment %d", segment.Sequence), item, func(part domain.Item) error {
			return r.sendSegment(ctx, part)
		})
		switch {
		case err != nil || !present:
		case r.owned || r.state.Creating || r.options.FillIncomplete:
			err = r.uploaded(ctx, segment)
		default:
			// The same file in an item this job never wrote to.
			err = &liveStop{fmt.Errorf("%w: %s", domain.ErrItemOwnershipUnverified, r.result.Identifier)}
		}
		switch {
		case err != nil:
			return errors.Join(failed, err, r.confirm(ctx, sent, earlier))
		case present:
		case known:
			earlier = append(earlier, segment)
		default:
			sent = append(sent, segment)
		}
	}
	return errors.Join(failed, r.confirm(ctx, sent, earlier))
}

// onlyLooks reports a file that was accepted before and is only looked for. A
// run with nothing else to do waits for such a file, unless it was accepted so
// long ago that waiting is over.
func (r *liveRun) onlyLooks(name string) bool {
	return r.accepted(name) && (r.once || !r.until.IsZero() || r.overdue(name))
}

// publishable returns the segments to upload, with the files they have now. A
// missing file is an error, but it does not keep the others.
func (r *liveRun) publishable(ctx context.Context) (waiting []domain.LiveSegment, missing error) {
	segments, err := r.Segments.ListLiveSegments(ctx, r.Job.ID)
	if err != nil {
		return nil, err
	}
	for _, segment := range segments {
		if !segment.UploadedAt.IsZero() || !r.state.Ended && segment.Sequence > r.state.PublicThrough {
			continue
		}
		path, info, err := r.locate(segment)
		if err != nil && r.arrived(ctx, segment) {
			err = r.uploaded(ctx, segment)
			if err == nil {
				continue
			}
		}
		if err != nil {
			missing = errors.Join(missing, err)
			continue
		}
		if segment.Path != path || segment.Size != info.Size() {
			segment.Path, segment.Size = path, info.Size()
			if err := r.Segments.SaveLiveSegment(ctx, segment); err != nil {
				return nil, err
			}
		}
		waiting = append(waiting, segment)
	}
	return waiting, missing
}

// arrived reports that this job's item holds a segment whose file is gone from the
// disk: its upload was the last thing before a power failure, and the ledger lost it.
// Only archive.org tells with a checksum that it has measured the file.
func (r *liveRun) arrived(ctx context.Context, segment domain.LiveSegment) bool {
	store, ok := r.Archive.(interface {
		Item(ctx context.Context, identifier string) (domain.ExistingItem, bool, error)
	})
	if !ok || !r.owned && !r.state.Creating {
		return false
	}
	item, found, err := store.Item(ctx, r.result.Identifier)
	return err == nil && found && slices.ContainsFunc(item.Originals, func(file domain.ArchivedFile) bool {
		return file.Name == segment.Name && file.Size == segment.Size && (file.MD5 != "" || r.recording != nil)
	})
}

// send puts the files of item into the archive, one with each call of put. It
// asks before, so files that arrived in an earlier try are not sent again, and
// files with other content are never overwritten. A file that archive.org has
// accepted is noted at once, so a later failure does not send it again. present
// is true when the archive lists them already. After a refused upload nothing is
// sent any more.
func (r *liveRun) send(ctx context.Context, step string, item domain.Item, put func(domain.Item) error) (present bool, err error) {
	name := item.Files[0].Name
	if r.accepted(name) && !r.state.Unsent[name] {
		return false, nil
	}
	err = r.retry(ctx, step, func() (err error) {
		if err := r.sendable(ctx); err != nil {
			return err
		}
		present, err = r.Archive.Present(ctx, item)
		if err == nil && !present {
			if r.refused != nil {
				return r.refused
			}
			if err = r.sendEach(item, put); errors.Is(err, domain.ErrArchiveRefused) {
				r.refused = err
				_ = r.sendable(ctx) // so that the end of this hold is noticed
			}
		}
		if errors.Is(err, domain.ErrRemoteFileDiffers) {
			return foreignContent(err)
		}
		return err
	})
	return present, err
}

// sendEach puts the files of item that archive.org has not accepted yet.
func (r *liveRun) sendEach(item domain.Item, put func(domain.Item) error) error {
	batch := item.Files[0].Name
	if len(item.Files) > 1 {
		if r.state.Unsent == nil {
			r.state.Unsent = map[string]bool{}
		}
		r.state.Unsent[batch] = true
	}
	for i, file := range item.Files {
		if r.accepted(file.Name) {
			continue
		}
		part := item
		part.Files = []domain.File{file}
		err := put(part)
		unanswered := errors.Is(err, domain.ErrUploadUnanswered)
		if err != nil && !unanswered {
			return err
		}
		if i == len(item.Files)-1 {
			delete(r.state.Unsent, batch)
		}
		if unanswered {
			// Like an accepted file it is only looked for from now on.
			r.warn(err)
			continue
		}
		r.noteAccepted(file.Name)
	}
	return nil
}

// put sends an item with one file. What a later run must know when this one is killed
// is noted on the way.
func (r *liveRun) put(ctx context.Context, item domain.Item, create bool) error {
	store, announcing := r.Archive.(ports.AnnouncingArchive)
	switch {
	case announcing && create:
		return store.UploadAnnounced(ctx, item, true, r.steps(item.Files[0].Name))
	case announcing:
		return store.AppendAnnounced(ctx, item, r.steps(item.Files[0].Name))
	case create:
		return r.Archive.Upload(ctx, item)
	}
	return r.Archive.Append(ctx, item)
}

func (r *liveRun) steps(name string) ports.UploadSteps {
	return ports.UploadSteps{
		Announce: func(context.Context, domain.SentFile) error { return nil }, // the ledger knows it
		HandOver: func(context.Context) error {
			if r.state.Unanswered == nil {
				r.state.Unanswered = map[string]time.Time{}
			}
			r.state.Unanswered[name] = r.now().UTC()
			return r.saveState()
		},
		TurnDown: func(context.Context) error {
			delete(r.state.Unanswered, name)
			return r.saveState()
		},
		Accept: func(context.Context) error { return nil }, // see noteAccepted
	}
}

func (r *liveRun) noteAccepted(name string) {
	if r.state.Accepted == nil {
		r.state.Accepted = map[string]time.Time{}
	}
	r.state.Accepted[name] = r.now().UTC()
	delete(r.state.Unanswered, name)
	r.owned, r.state.Owned = true, true
	if err := r.saveState(); err != nil {
		r.warn(err)
	}
}

// sentAt is when archive.org accepted the file, or got all of it without an answer.
func (r *liveRun) sentAt(name string) time.Time {
	if at, found := r.state.Accepted[name]; found {
		return at
	}
	return r.state.Unanswered[name]
}

// accepted reports that archive.org took the file, or may have, and the user has not
// asked since to send it again. It may need hours to list it, and sending it again
// could make a second copy.
func (r *liveRun) accepted(name string) bool {
	at := r.sentAt(name)
	return !at.IsZero() && at.After(r.Job.Options.Resend)
}

// overdue reports a file that archive.org accepted so long ago that it had
// enough time to list it.
func (r *liveRun) overdue(name string) bool {
	return r.accepted(name) && r.now().Sub(r.sentAt(name)) >= liveListingTime
}

// unlisted marks err with domain.ErrUploadUnlisted when one of files is
// overdue, so that the job stops and leaves it to its user.
func (r *liveRun) unlisted(err error, files []domain.File) error {
	if slices.ContainsFunc(files, func(file domain.File) bool { return r.overdue(file.Name) }) {
		return fmt.Errorf("%w: %w", domain.ErrUploadUnlisted, err)
	}
	return err
}

// verify waits until the archive lists the files of item.
func (r *liveRun) verify(ctx context.Context, step string, item domain.Item) error {
	err := r.retry(ctx, step, func() error {
		r.emit(EventVerifying, r.result)
		if err := r.Archive.Verify(ctx, item); err != nil {
			return fmt.Errorf("verify upload: %w", err)
		}
		return nil
	})
	if err == nil || ctx.Err() != nil {
		return err
	}
	return r.unlisted(err, item.Files)
}

// confirm proves that the archive holds segments it has accepted: it waits for
// the ones sent just now, and looks once for the earlier ones.
func (r *liveRun) confirm(ctx context.Context, sent, earlier []domain.LiveSegment) error {
	var failed error
	if len(sent) > 0 {
		failed = r.verify(ctx, "verify live segments", r.segmentItem(sent...))
		if failed != nil && (ctx.Err() != nil || len(sent)+len(earlier) == 1) {
			return failed
		}
	}
	var unlisted error
	for _, segment := range sent {
		if failed == nil {
			unlisted = errors.Join(unlisted, r.uploaded(ctx, segment))
		} else {
			// One that is not listed must not keep the others.
			unlisted = errors.Join(unlisted, r.look(ctx, segment))
		}
	}
	for _, segment := range earlier {
		unlisted = errors.Join(unlisted, r.look(ctx, segment))
	}
	if unlisted == nil {
		return nil
	}
	return errors.Join(failed, unlisted)
}

// look asks the archive once for a segment it has accepted.
func (r *liveRun) look(ctx context.Context, segment domain.LiveSegment) error {
	present, err := r.Archive.Present(ctx, r.segmentItem(segment))
	switch {
	case errors.Is(err, domain.ErrRemoteFileDiffers):
		return foreignContent(err)
	case err != nil:
		return err
	case !present:
		return r.unlisted(fmt.Errorf("live segment %d: %w", segment.Sequence, errLiveUnlisted), r.segmentItem(segment).Files)
	}
	return r.uploaded(ctx, segment)
}

// uploaded notes in the ledger that the archive holds a segment and only then
// deletes the local file.
func (r *liveRun) uploaded(ctx context.Context, segment domain.LiveSegment) error {
	err := r.retry(ctx, fmt.Sprintf("save upload of live segment %d", segment.Sequence), func() error {
		return r.Segments.MarkLiveSegmentUploaded(ctx, segment.JobID, segment.Sequence, r.now().UTC())
	})
	if err != nil {
		return err
	}
	r.owned, r.result.MadeProgress = true, true
	delete(r.state.Accepted, segment.Name)
	delete(r.state.Unanswered, segment.Name)
	r.discard(segment.Path)
	return nil
}

func (r *liveRun) sendSegment(ctx context.Context, item domain.Item) error {
	create, err := r.destination(ctx)
	if err != nil {
		return err
	}
	r.emit(EventUploading, r.result)
	if !create {
		return r.put(r.tellWaits(ctx), item, false)
	}
	creating := r.state.Creating
	r.state.Creating = true
	if err := r.saveState(); err != nil {
		return err
	}
	err = r.put(r.tellWaits(ctx), item, true)
	if errors.Is(err, domain.ErrNothingUploaded) && !creating {
		// Nothing was stored, so an item that appears later is not this job's.
		r.state.Creating = false
		return errors.Join(err, r.saveState())
	}
	return err
}

// destination decides whether the item must be created or may be appended to.
// A job appends only to its own item, which is proved by a segment the ledger
// lists as uploaded or by an upload of this job that archive.org accepted, to an
// item without media that the user asked to fill, or to one that the user
// declared their own. Any other item belongs to somebody else, whatever its name.
func (r *liveRun) destination(ctx context.Context) (create bool, err error) {
	if r.owned {
		return false, nil
	}
	existing, found, err := r.find(ctx)
	switch {
	case errors.Is(err, domain.ErrIdentifierTaken):
		return false, &liveStop{fmt.Errorf("check live item: %w", err)}
	case err != nil:
		return false, fmt.Errorf("check live item: %w", err)
	}
	ours := existing.Identifier == r.result.Identifier
	fill := r.options.FillIncomplete && !existing.HasMedia
	switch {
	case !found, fill && !ours:
		return true, nil
	case fill, ours && r.options.Proof.claims(existing.Identifier):
		return false, nil
	case ours && r.state.Creating:
		// The creating upload was sent, but its answer was lost. The archive
		// may still have to list the file, so this is worth another try.
		return false, fmt.Errorf("%w: %s does not list the first segment", domain.ErrItemOwnershipUnverified, existing.Identifier)
	default:
		return false, &liveStop{fmt.Errorf("%w: %s", domain.ErrItemOwnershipUnverified, existing.Identifier)}
	}
}

// foreignContent is the final error for a file name that is taken in the item.
func foreignContent(err error) error {
	return &liveStop{fmt.Errorf("%w: %w", domain.ErrItemOwnershipUnverified, err)}
}
