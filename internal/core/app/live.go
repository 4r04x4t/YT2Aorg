package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/livechat"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const defaultLiveSegmentDuration = 45 * time.Minute

// LiveArchiver records one live stream, appends each closed segment to one
// Internet Archive item, and deletes the local file only after its checkpoint
// is durable.
type LiveArchiver struct {
	Job             domain.Job
	Recorder        ports.LiveRecorder
	Resolver        ports.Resolver
	Archive         ports.Archive
	Segments        ports.LiveSegmentStore
	Items           ItemFactory
	WorkDir         string
	Chat            domain.ChatMode
	ChatProcessor   *livechat.Processor
	OnWarning       func(error)
	SegmentDuration time.Duration
	OnEvent         func(Event)
}

// ArchiveMany implements ArchiveJobRunner. Live jobs contain exactly one URL.
func (a *LiveArchiver) ArchiveMany(
	ctx context.Context,
	urls []string,
	options Options,
) (Report, error) {
	if len(urls) != 1 {
		return Report{}, fmt.Errorf("live job contains %d URLs, want one", len(urls))
	}
	if err := a.validate(); err != nil {
		return Report{}, err
	}
	return a.run(ctx, urls[0], options)
}

func (a *LiveArchiver) run(ctx context.Context, url string, options Options) (Report, error) {
	result := Result{URL: url}
	a.emit(EventChecking, result)
	info, err := a.Resolver.Probe(ctx, url, options.Fetch)
	if err != nil {
		return Report{Results: []Result{result.fail(err)}}, nil
	}
	if err := checkLiveAccess(info, options); err != nil {
		return Report{Results: []Result{liveFailure(result, err)}}, nil
	}
	result.Identifier = a.Items.Identifier(info)
	result.Title = info.Title
	segments, err := a.Segments.ListLiveSegments(ctx, a.Job.ID)
	if err != nil {
		return Report{Results: []Result{result.fail(err)}}, nil
	}
	existing, found, err := a.Archive.Find(ctx, info)
	if err != nil {
		return Report{Results: []Result{result.fail(fmt.Errorf("check live item: %w", err))}}, nil
	}
	if skipExistingLiveItem(segments, existing, found, options.FillIncomplete) {
		return Report{Results: []Result{result.skip(existing)}}, nil
	}
	if options.DryRun {
		result.Status = StatusPlanned
		result.Metadata = a.Items.Metadata(info, options.Collection, options.Meta)
		return Report{Results: []Result{result}}, nil
	}

	dir := filepath.Join(a.WorkDir, a.Job.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Report{Results: []Result{result.fail(err)}}, nil
	}
	metadata := a.Items.Metadata(info, options.Collection, options.Meta)
	if err := a.recoverLiveSegments(ctx, &result, info, metadata, segments, found, options); err != nil {
		return Report{Results: []Result{liveFailure(result, err)}}, nil
	}
	resume, err := a.Segments.NextLiveSegmentSequence(ctx, a.Job.ID)
	if err != nil {
		return Report{Results: []Result{result.fail(err)}}, nil
	}
	a.emit(EventDownloading, result)
	recorded, err := a.Recorder.Record(ctx, ports.LiveRecordRequest{
		JobID: a.Job.ID, ID: info.ID, URL: url, Info: info, Dir: dir,
		Fetch: options.Fetch, SegmentDuration: a.segmentDuration(),
		ResumeSequence: resume, Chat: a.Chat,
	}, func(callbackCtx context.Context, segment domain.LiveSegment) error {
		return a.uploadSegment(callbackCtx, &result, info, metadata, segment, found, options)
	})
	if err != nil {
		return Report{Results: []Result{liveFailure(result, fmt.Errorf("record live stream: %w", err))}}, nil
	}
	if err := a.processLiveFiles(ctx, result, info, recorded.Files, options); err != nil {
		return Report{Results: []Result{liveFailure(result, err)}}, nil
	}
	if recorded.CoverageKnown {
		a.Job.LiveFromStart = recorded.LiveFromStart
	}
	if !recorded.FirstCapturedAt.IsZero() {
		a.Job.FirstCapturedAt = recorded.FirstCapturedAt
	}
	result.Status = StatusDone
	result.ItemURL = itemURL(result.Identifier)
	result.Metadata = metadata
	setLiveCoverage(result.Metadata, recorded.CoverageKnown, recorded.LiveFromStart, recorded.FirstCapturedAt)
	a.emitLiveDone(result, recorded)
	return Report{Results: []Result{result}}, nil
}

func skipExistingLiveItem(segments []domain.LiveSegment, existing domain.ExistingItem, found, fill bool) bool {
	return len(segments) == 0 && found && (existing.HasMedia || !fill)
}

func checkLiveAccess(info domain.Info, options Options) error {
	switch info.Availability {
	case "public", "subscriber_only", "premium_only":
	default:
		return domain.ErrAccessUnverified
	}
	// Live publication does not yet support per-channel authorization.
	options.IncludeMembersOnly = false
	return checkAccessPolicy(info, options)
}

func liveFailure(result Result, err error) Result {
	result = result.fail(err)
	if errors.Is(err, domain.ErrMembersOnly) {
		result.Status = StatusBlocked
	}
	return result
}

func (a *LiveArchiver) recheckLiveAccess(ctx context.Context, url string, original domain.Info, options Options) error {
	current, err := a.Resolver.Probe(ctx, url, options.Fetch)
	if err != nil {
		return fmt.Errorf("recheck live access: %w", err)
	}
	if current.ID != original.ID || current.Extractor != original.Extractor {
		return fmt.Errorf("%w: live metadata identity changed", domain.ErrAccessUnverified)
	}
	if err := checkLiveAccess(current, options); err != nil {
		return fmt.Errorf("recheck live access: %w", err)
	}
	return nil
}

func (a *LiveArchiver) recoverLiveSegments(
	ctx context.Context,
	result *Result,
	info domain.Info,
	metadata domain.Metadata,
	segments []domain.LiveSegment,
	found bool,
	options Options,
) error {
	for _, segment := range segments {
		if segment.UploadedAt.IsZero() {
			if err := a.uploadSegment(ctx, result, info, metadata, segment, found, options); err != nil {
				return fmt.Errorf("recover live segment: %w", err)
			}
		}
	}
	return nil
}

func (a *LiveArchiver) uploadSegment(
	ctx context.Context,
	result *Result,
	info domain.Info,
	metadata domain.Metadata,
	segment domain.LiveSegment,
	knownItem bool,
	options Options,
) error {
	path, err := a.privateSegmentPath(segment.Path)
	if err != nil {
		return err
	}
	segment.Path = path
	infoStat, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat live segment: %w", err)
	}
	segment.Size = infoStat.Size()
	if err := a.Segments.SaveLiveSegment(ctx, segment); err != nil {
		return err
	}
	checkpoint, err := a.Segments.GetLiveSegment(ctx, segment.JobID, segment.Sequence)
	if err != nil {
		return err
	}
	if !checkpoint.UploadedAt.IsZero() {
		return removeLiveSegment(path)
	}

	segmentMetadata := cloneMetadata(metadata)
	setLiveCoverage(segmentMetadata, segment.CoverageKnown, segment.LiveFromStart, segment.CapturedAt)
	item := domain.Item{
		Identifier: result.Identifier,
		Metadata:   segmentMetadata,
		Files: []domain.File{{
			Name: segment.Name, Path: path, Size: segment.Size,
		}},
	}
	// Present and not Verify: Verify waits for hours until a file is listed,
	// and this one normally was not sent yet. Append compares the files again,
	// so an answer that settles nothing does no harm.
	if present, err := a.Archive.Present(ctx, item); err == nil && present {
		return a.finishSegment(ctx, segment, path)
	}
	if err := a.recheckLiveAccess(ctx, result.URL, info, options); err != nil {
		return err
	}
	a.emit(EventUploading, *result)
	_, found, err := a.Archive.Find(ctx, info)
	if err != nil {
		return fmt.Errorf("check live segment: %w", err)
	}
	found = found || knownItem
	switch {
	case found:
		err = a.Archive.Append(ctx, item)
	case segment.Sequence == 1 && !found:
		err = a.Archive.Upload(ctx, item)
	default:
		err = fmt.Errorf("live item %s disappeared before segment %d", item.Identifier, segment.Sequence)
	}
	if err != nil {
		return err
	}
	a.emit(EventVerifying, *result)
	if err := a.Archive.Verify(ctx, item); err != nil {
		return fmt.Errorf("verify live segment: %w", err)
	}
	return a.finishSegment(ctx, segment, path)
}

func setLiveCoverage(metadata domain.Metadata, known, fromStart bool, capturedAt time.Time) {
	if known {
		metadata.Set("live_from_start", strconv.FormatBool(fromStart))
	}
	if !capturedAt.IsZero() {
		metadata.Set("first_captured_at", capturedAt.UTC().Format(time.RFC3339))
	}
}

func (a *LiveArchiver) processLiveFiles(
	ctx context.Context,
	result Result,
	info domain.Info,
	rawFiles []domain.File,
	options Options,
) error {
	if (a.Chat == "" || a.Chat == domain.ChatOff) || len(rawFiles) == 0 {
		return nil
	}
	if err := a.recheckLiveAccess(ctx, result.URL, info, options); err != nil {
		return err
	}
	if a.ChatProcessor == nil {
		return errors.New("live chat processor is nil")
	}
	files := append([]domain.File(nil), rawFiles...)
	for _, raw := range rawFiles {
		processed, err := a.ChatProcessor.Process(ctx, raw, result.Identifier, a.Chat)
		if err != nil {
			return fmt.Errorf("process live chat: %w", err)
		}
		for _, warning := range processed.Warnings {
			if a.OnWarning != nil {
				a.OnWarning(warning)
			}
		}
		files = append(files, processed.Files...)
	}
	return a.appendLiveFiles(ctx, result.Identifier, files)
}

func (a *LiveArchiver) appendLiveFiles(
	ctx context.Context,
	identifier string,
	files []domain.File,
) error {
	var missing []domain.File
	for _, file := range files {
		item := domain.Item{
			Identifier: identifier,
			Files:      []domain.File{file},
		}
		if present, err := a.Archive.Present(ctx, item); err != nil || !present {
			missing = append(missing, file)
		}
	}
	if len(missing) > 0 {
		item := domain.Item{Identifier: identifier, Files: missing}
		if err := a.Archive.Append(ctx, item); err != nil {
			return err
		}
		if err := a.Archive.Verify(ctx, item); err != nil {
			return err
		}
	}
	for _, file := range files {
		if err := removeLiveSegment(file.Path); err != nil {
			return err
		}
	}
	return nil
}

func (a *LiveArchiver) finishSegment(
	ctx context.Context,
	segment domain.LiveSegment,
	path string,
) error {
	if err := a.Segments.MarkLiveSegmentUploaded(ctx, segment.JobID, segment.Sequence, time.Now().UTC()); err != nil {
		return err
	}
	return removeLiveSegment(path)
}

func (a *LiveArchiver) privateSegmentPath(path string) (string, error) {
	absoluteDir, err := filepath.Abs(filepath.Join(a.WorkDir, a.Job.ID))
	if err != nil {
		return "", fmt.Errorf("resolve live work directory: %w", err)
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve live segment: %w", err)
	}
	relative, err := filepath.Rel(absoluteDir, absolutePath)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("live segment %s is outside its private work directory", path)
	}
	return absolutePath, nil
}

func removeLiveSegment(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete live segment: %w", err)
	}
	return nil
}

func (a *LiveArchiver) validate() error {
	switch {
	case a.Recorder == nil:
		return errors.New("live recorder is nil")
	case a.Resolver == nil:
		return errors.New("live resolver is nil")
	case a.Archive == nil:
		return errors.New("live archive is nil")
	case a.Segments == nil:
		return errors.New("live segment store is nil")
	case a.Items == nil:
		return errors.New("live item factory is nil")
	case a.WorkDir == "":
		return errors.New("live work directory is empty")
	case a.Chat != "" && a.Chat != domain.ChatOff && a.ChatProcessor == nil:
		return errors.New("live chat processor is nil")
	default:
		return nil
	}
}

func (a *LiveArchiver) segmentDuration() time.Duration {
	if a.SegmentDuration > 0 {
		return a.SegmentDuration
	}
	return defaultLiveSegmentDuration
}

func (a *LiveArchiver) emit(kind EventKind, result Result) {
	if a.OnEvent != nil {
		a.OnEvent(Event{
			Kind: kind, URL: result.URL, Identifier: result.Identifier,
			Title: result.Title,
		})
	}
}

func (a *LiveArchiver) emitLiveDone(result Result, recorded ports.LiveRecordResult) {
	if a.OnEvent != nil {
		a.OnEvent(Event{
			Kind: EventDone, URL: result.URL, Identifier: result.Identifier,
			Title: result.Title, LiveFromStart: recorded.LiveFromStart,
			LiveCoverageSet: recorded.CoverageKnown, FirstCapturedAt: recorded.FirstCapturedAt,
		})
	}
}

func cloneMetadata(metadata domain.Metadata) domain.Metadata {
	cloned := make(domain.Metadata, len(metadata))
	for key, values := range metadata {
		cloned[key] = append([]string(nil), values...)
	}
	return cloned
}

var _ ArchiveJobRunner = (*LiveArchiver)(nil)
