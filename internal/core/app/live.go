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
	// Live recording has no per-channel publication authorization yet.
	policyOptions := options
	policyOptions.IncludeMembersOnly = false
	if err := checkAccessPolicy(info, policyOptions); err != nil {
		return Report{Results: []Result{result.fail(err)}}, nil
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
	if len(segments) == 0 && found && existing.HasMedia {
		return Report{Results: []Result{result.skip(existing)}}, nil
	}

	dir := filepath.Join(a.WorkDir, a.Job.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Report{Results: []Result{result.fail(err)}}, nil
	}
	metadata := a.Items.Metadata(info, options.Collection, options.Meta)
	if err := a.recoverLiveSegments(ctx, &result, info, metadata, segments, found, policyOptions); err != nil {
		return Report{Results: []Result{result.fail(err)}}, nil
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
		return a.uploadSegment(callbackCtx, &result, info, metadata, segment, found, policyOptions)
	})
	if err != nil {
		return Report{Results: []Result{result.fail(fmt.Errorf("record live stream: %w", err))}}, nil
	}
	if err := a.processLiveFiles(ctx, result, recorded.Files, info, policyOptions); err != nil {
		return Report{Results: []Result{result.fail(err)}}, nil
	}
	a.Job.LiveFromStart = recorded.LiveFromStart
	a.Job.FirstCapturedAt = recorded.FirstCapturedAt
	result.Status = StatusDone
	result.ItemURL = itemURL(result.Identifier)
	result.Metadata = metadata
	result.Metadata.Set("live_from_start", strconv.FormatBool(recorded.LiveFromStart))
	if !recorded.FirstCapturedAt.IsZero() {
		result.Metadata.Set("first_captured_at", recorded.FirstCapturedAt.UTC().Format(time.RFC3339))
	}
	a.emitLiveDone(result, recorded)
	return Report{Results: []Result{result}}, nil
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
	segmentMetadata.Set("live_from_start", strconv.FormatBool(segment.LiveFromStart))
	if !segment.CapturedAt.IsZero() {
		segmentMetadata.Set("first_captured_at", segment.CapturedAt.UTC().Format(time.RFC3339))
	}
	item := domain.Item{
		Identifier: result.Identifier,
		Metadata:   segmentMetadata,
		Files: []domain.File{{
			Name: segment.Name, Path: path, Size: segment.Size,
		}},
	}
	done, err := a.verifyOrCheckLivePublication(ctx, *result, info, options, item, segment, path)
	if done || err != nil {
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
	case segment.Sequence == 1:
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

func (a *LiveArchiver) verifyOrCheckLivePublication(
	ctx context.Context,
	result Result,
	info domain.Info,
	options Options,
	item domain.Item,
	segment domain.LiveSegment,
	path string,
) (bool, error) {
	if err := a.Archive.Verify(ctx, item); err == nil {
		return true, a.finishSegment(ctx, segment, path)
	}
	return false, a.checkLivePublication(ctx, result.URL, info, options)
}

func (a *LiveArchiver) checkLivePublication(ctx context.Context, url string, expected domain.Info, options Options) error {
	current, err := a.Resolver.Probe(ctx, url, options.Fetch)
	if err != nil {
		return fmt.Errorf("recheck live access: %w", err)
	}
	if current.ID != expected.ID || current.Extractor != expected.Extractor {
		return errors.New("recheck live access: source identity changed")
	}
	if err := checkAccessPolicy(current, options); err != nil {
		return fmt.Errorf("recheck live access: %w", err)
	}
	return nil
}

func (a *LiveArchiver) processLiveFiles(
	ctx context.Context,
	result Result,
	rawFiles []domain.File,
	info domain.Info,
	options Options,
) error {
	if (a.Chat == "" || a.Chat == domain.ChatOff) || len(rawFiles) == 0 {
		return nil
	}
	if err := a.checkLivePublication(ctx, result.URL, info, options); err != nil {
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
		if err := a.Archive.Verify(ctx, item); err != nil {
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
			LiveCoverageSet: true, FirstCapturedAt: recorded.FirstCapturedAt,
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
