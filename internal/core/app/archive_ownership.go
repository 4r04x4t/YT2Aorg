package app

import (
	"context"
	"crypto/md5" // #nosec G501 -- archive.org lists MD5 checksums
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// UploadProof is the evidence that connects one queued job with the item it
// creates (ADR-0014). Without it, an item that exists already is never touched.
type UploadProof struct {
	// Journal names the files that this and earlier attempts were about to send.
	// It proves an item to be the job's own unless the user declared it, and it
	// tells in both cases what the archive may still have to list.
	Journal domain.UploadJournal
	// OwnItem is an item that the user declared their own for this job.
	OwnItem string
	// Unfinished is an item that the job began and left without a journal.
	Unfinished string
	// Resend is when the user last asked to send again what the archive had not listed.
	Resend time.Time
	// Save stores the journal with the job. It must fail when the job no longer
	// belongs to this worker, because a file is sent right after it. An empty
	// journal means that the file is not in the journal.
	Save func(ctx context.Context, journal domain.UploadJournal) error
	// Now returns the current time.
	Now func() time.Time
}

// ownItem is an unfinished item that this job may add to.
type ownItem struct {
	// listed are all files of the item, uploaded those that somebody sent.
	listed, uploaded []string
	// originals describe the uploaded files.
	originals []domain.ArchivedFile
	// media is true when the item holds the video, complete when it lacks
	// nothing at all.
	media, complete bool
}

// playable reports whether the item holds the complete video.
func (o *ownItem) playable() bool { return o != nil && o.media }

// provesOwner reports whether a file with this name is different in every
// attempt. The info.json is: it contains the second in which it was written.
// Description, thumbnail and sometimes the video are the same for everybody who
// archives the video, so they prove nothing.
func provesOwner(name string) bool { return strings.HasSuffix(name, ".info.json") }

// lookupOwn decides what the evidence of the job can decide: that there is no
// item yet, that the job has to wait for the archive, or that the item is the
// job's own. Otherwise decided is false, and the rules for the items of others
// apply. item and done are the results of lookup.
func (a *Archiver) lookupOwn(
	ctx context.Context, res *Result, identifier string, existing domain.ExistingItem, found bool, opts Options,
) (item existingState, done, decided bool) {
	if err := opts.Proof.observe(ctx, identifier, existing); err != nil {
		res.fail(fmt.Errorf("record what the item holds: %w", err))
		return existingState{}, true, true
	}
	var own *ownItem
	var pending error
	switch {
	case !found:
		pending = opts.Proof.awaitListing(identifier)
	case existing.Identifier == identifier:
		own, pending = opts.Proof.recognise(existing, opts.Fetch.Mode())
	}
	switch {
	case pending != nil:
		res.fail(pending)
		return existingState{}, true, true
	case own == nil:
		return existingState{}, false, !found
	}
	res.Collections = existing.Collections // those of the first upload, whatever is chosen now
	if own.complete {
		res.Identifier = existing.Identifier
		opts.Proof.recall(res)
		a.finished(opts, res)
		return existingState{}, true, true
	}
	return existingState{found: true, own: own, identifier: identifier, originals: existing.Originals}, false, true
}

// recall completes the result of an attempt that found the item complete with
// what the attempt that sent the files knew about its extras.
func (p *UploadProof) recall(res *Result) {
	if res.Extras != (domain.ExtrasReport{}) || len(res.Warnings) > 0 {
		return // it is the same attempt
	}
	res.Extras = p.Journal.Extras
	if p.Journal.Missing != "" {
		res.Warnings = []error{errors.New(p.Journal.Missing)}
	}
}

// claims reports whether the user declared the item their own.
func (p *UploadProof) claims(identifier string) bool {
	return p != nil && p.OwnItem != "" && p.OwnItem == identifier
}

// leftUnfinished reports an item that the job began and that still lacks the
// file saying what the video is.
func (p *UploadProof) leftUnfinished(existing domain.ExistingItem) bool {
	return p != nil && p.Unfinished == existing.Identifier && existing.HasMedia &&
		!slices.ContainsFunc(existing.Originals, func(file domain.ArchivedFile) bool {
			return strings.HasSuffix(file.Name, ".info.json")
		})
}

// missingSideFiles returns domain.ErrSideFilesMissing for an item that the job began
// without a record, when it holds the video with its info.json and lacks smaller files.
// Every item gets these two when the site has them, which the item itself cannot tell.
func (p *UploadProof) missingSideFiles(existing domain.ExistingItem) error {
	if p == nil || p.Unfinished != existing.Identifier || !existing.HasMedia || p.leftUnfinished(existing) {
		return nil
	}
	var missing []string
	if !slices.ContainsFunc(existing.Originals, func(file domain.ArchivedFile) bool { return strings.HasSuffix(file.Name, descriptionSuffix) }) {
		missing = append(missing, "description")
	}
	if !slices.ContainsFunc(existing.Originals, func(file domain.ArchivedFile) bool { return isImageFile(file.Name) }) {
		missing = append(missing, "thumbnail")
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s", domain.ErrSideFilesMissing, strings.Join(missing, ", "))
}

// MissingSideFiles returns the files that the message of a job names when its item lacks
// side files: "description", "thumbnail" or both.
func MissingSideFiles(message string) []string {
	names, ok := strings.CutPrefix(message, domain.ErrSideFilesMissing.Error()+": ")
	if !ok {
		return nil
	}
	return strings.Split(names, ", ")
}

// sentTo reports whether the journal is about the item.
func (p *UploadProof) sentTo(identifier string) bool {
	return p != nil && p.Journal.Identifier == identifier
}

// item is the identifier of the item that the evidence is about, or "".
func (p *UploadProof) item() string {
	if p == nil {
		return ""
	}
	return first(p.OwnItem, p.Journal.Identifier)
}

// recognise decides whether the job may write to an existing item with its
// identifier. Unless the user declared the item their own, every uploaded file
// must be one that the job was about to send, with the same content, and one of
// them must prove the owner. Every other item is nil. The error is an
// UploadPendingError while the archive has not told enough.
func (p *UploadProof) recognise(existing domain.ExistingItem, mode domain.StreamMode) (*ownItem, error) {
	claimed := p.claims(existing.Identifier)
	if !claimed && !p.sentTo(existing.Identifier) {
		return nil, nil
	}
	proven, unmeasured, foreign := p.compare(existing.Originals)
	if foreign && !claimed {
		return nil, nil
	}
	if pending := p.unlisted(existing.Identifier, existing.Originals); pending != nil {
		return nil, pending
	}
	if claimed || proven && unmeasured == "" {
		return p.describe(existing, mode), nil
	}
	reason := "the item does not list the info.json yet"
	if unmeasured != "" {
		reason = "the checksum of " + unmeasured + " is not known yet"
	}
	if pending := p.pending(p.lastSent(), reason); pending != nil {
		return nil, pending
	}
	return nil, nil
}

// compare checks the uploaded files of an item against the journal. foreign
// means that one of them is not from this job; unmeasured names one whose
// checksum the archive has not computed yet.
func (p *UploadProof) compare(files []domain.ArchivedFile) (proven bool, unmeasured string, foreign bool) {
	for _, file := range files {
		switch {
		case !p.Journal.Mentions(file.Name):
			return false, "", true
		case file.MD5 == "":
			unmeasured = file.Name
		case !p.Journal.Holds(file.Name, file.Size, file.MD5):
			return false, "", true
		case provesOwner(file.Name):
			proven = true
		}
	}
	return proven, unmeasured, false
}

// describe compares the item with what the finished one holds. The journal knows
// the names. Without one, a lone separate stream does not count as the video:
// lacks compares it with the new download.
func (p *UploadProof) describe(existing domain.ExistingItem, mode domain.StreamMode) *ownItem {
	own := &ownItem{listed: existing.Files, originals: existing.Originals}
	media, streams := 0, 0
	for _, file := range existing.Originals {
		own.uploaded = append(own.uploaded, file.Name)
		if domain.IsMediaFile(file.Name) {
			media++
			if isStreamFile(file.Name) {
				streams++
			}
		}
	}
	if !p.sentTo(existing.Identifier) || len(p.Journal.Names) == 0 {
		own.media = media > streams || streams > 1
		return own
	}
	own.media, own.complete = media > 0, true
	for _, name := range p.Journal.Names {
		switch {
		case slices.Contains(own.uploaded, name):
		case !domain.IsMediaFile(name):
			own.complete = false
		case mode == domain.StreamsSeparate || !own.media:
			own.media, own.complete = false, false
		}
	}
	return own
}

// isStreamFile reports whether name is that of a separate video or audio stream,
// "<id>.f<format>.<extension>".
func isStreamFile(name string) bool {
	return domain.IsMediaFile(name) && strings.Contains(strings.TrimSuffix(name, path.Ext(name)), ".f")
}

// follow returns what an upload of files has to note. Every step fails when the job no
// longer belongs to this worker. The journal grows only for an item that is the job's
// own or the user's.
func (p *UploadProof) follow(res *Result, item existingState, files []domain.File) ports.UploadSteps {
	if item.found && item.own == nil {
		save := p.sendWithoutProof
		return ports.UploadSteps{
			Announce: func(ctx context.Context, _ domain.SentFile) error { return save(ctx) },
			HandOver: save, TurnDown: save, Accept: save,
		}
	}
	next := p.Journal
	if next.Identifier != res.Identifier {
		next = domain.UploadJournal{Identifier: res.Identifier}
	}
	next.Names, next.Extras, next.Missing = nil, res.Extras, ""
	if gaps := res.missingExtras(); gaps != nil {
		next.Missing = gaps.Error()
	}
	if item.own != nil {
		next.Names = slices.Clone(item.own.uploaded)
	}
	for _, file := range files {
		if !slices.Contains(next.Names, file.Name) {
			next.Names = append(next.Names, file.Name)
		}
	}
	return p.steps(next, len(files))
}

// steps note an upload of so many files in the journal next. A stop must not lose what
// is known about a file, because the next run would then send it again.
func (p *UploadProof) steps(next domain.UploadJournal, files int) ports.UploadSteps {
	save := func(ctx context.Context) error {
		p.Journal = next
		return p.Save(context.WithoutCancel(ctx), next)
	}
	note := func(change func(domain.UploadJournal) domain.UploadJournal) func(context.Context) error {
		return func(ctx context.Context) error {
			next = change(next)
			return save(ctx)
		}
	}
	announced := 0
	return ports.UploadSteps{
		Announce: func(ctx context.Context, file domain.SentFile) error {
			announced++
			file.At = p.Now()
			next = next.Announce(file)
			next.More = announced < files
			return save(ctx)
		},
		HandOver: note(domain.UploadJournal.HandOver),
		TurnDown: note(domain.UploadJournal.TurnDown),
		Accept:   note(domain.UploadJournal.Accept),
	}
}

// sendWithoutProof notes that the job sends files which the journal does not name.
// The job must not say later that it has sent nothing.
func (p *UploadProof) sendWithoutProof(ctx context.Context) error {
	return p.Save(ctx, p.Journal)
}

// lacks returns the downloaded files that the item still needs.
//
// Once the item holds the video, only side files with new names are added: the
// other ones belong to that video, and the video of the new download may
// differ from it. Until then the new download replaces the side files, which
// are this job's own, so that they describe the video that follows; one with the
// same content is not sent again. A second
// thumbnail in another format is never added.
//
// Files cannot be removed again. When the item holds one of several media files
// and the new download has none with that name, the item cannot be completed
// without a duplicate, so the error is domain.ErrOtherStreams.
func (o *ownItem) lacks(files []domain.File) ([]domain.File, error) {
	whole := o.media
	if !whole {
		var err error
		if whole, err = o.holdsStreams(files); err != nil {
			return nil, err
		}
	}
	var left []domain.File
	for _, file := range files {
		present := slices.Contains(o.listed, file.Name)
		if same, err := holdsFile(o.originals, file); err != nil {
			return nil, fmt.Errorf("compare %s with the item: %w", file.Name, err)
		} else if same {
			continue
		}
		switch {
		case domain.IsMediaFile(file.Name) && (whole || present):
		case whole && present:
		case isImageFile(file.Name) && !present && o.hasImage():
		default:
			left = append(left, file)
		}
	}
	return left, nil
}

// holdsFile reports whether an item with these files has one with this name and content
// already. The archive has accepted it, so it is not sent once more.
func holdsFile(originals []domain.ArchivedFile, file domain.File) (bool, error) {
	for _, listed := range originals {
		if listed.Name != file.Name || listed.Size != file.Size || listed.MD5 == "" {
			continue
		}
		sum, err := contentSum(file.Path)
		return strings.EqualFold(sum, listed.MD5), err
	}
	return false, nil
}

// contentSum returns the MD5 checksum of a file, which is what archive.org lists.
func contentSum(path string) (string, error) {
	file, err := os.Open(path) // #nosec G304 -- a file of our own download
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	sum := md5.New() // #nosec G401 -- a checksum, not security
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// holdsStreams compares the media of an unfinished item with those of a new
// download. all is true when the item holds every one of them.
func (o *ownItem) holdsStreams(files []domain.File) (all bool, err error) {
	var wanted, unwanted []string
	for _, file := range files {
		if domain.IsMediaFile(file.Name) {
			wanted = append(wanted, file.Name)
		}
	}
	for _, name := range o.uploaded {
		if domain.IsMediaFile(name) && !slices.Contains(wanted, name) {
			unwanted = append(unwanted, name)
		}
	}
	if len(unwanted) > 0 {
		return false, fmt.Errorf("%w: %s", domain.ErrOtherStreams, strings.Join(unwanted, ", "))
	}
	missing := func(name string) bool { return !slices.Contains(o.uploaded, name) }
	return len(wanted) > 0 && !slices.ContainsFunc(wanted, missing), nil
}

// UnwantedStream returns the file that the message of a job names when an
// unfinished item holds a stream that the site no longer delivers. Several files
// are separated by commas.
func UnwantedStream(message string) (name string, ok bool) {
	return strings.CutPrefix(message, domain.ErrOtherStreams.Error()+": ")
}

func (o *ownItem) hasImage() bool { return slices.ContainsFunc(o.uploaded, isImageFile) }

func isImageFile(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif", ".image":
		return true
	}
	return false
}
