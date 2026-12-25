//go:build integration

package ytdlp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// growingArchive is a memoryArchive that also takes further files.
type growingArchive struct{ memoryArchive }

func (a *growingArchive) Append(ctx context.Context, item domain.Item) error {
	item.Identifier, item.Metadata = a.item.Identifier, a.item.Metadata
	return a.Upload(ctx, item)
}

func (a *growingArchive) Present(_ context.Context, item domain.Item) (bool, error) {
	return !slices.ContainsFunc(item.Files, func(file domain.File) bool { return a.files[file.Name] == "" }), nil
}

// segmentList is the ledger of one job.
type segmentList struct {
	ports.LiveSegmentStore
	segments []domain.LiveSegment
}

func (l *segmentList) at(sequence int) int {
	return slices.IndexFunc(l.segments, func(s domain.LiveSegment) bool { return s.Sequence == sequence })
}

func (l *segmentList) SaveLiveSegment(_ context.Context, segment domain.LiveSegment) error {
	if at := l.at(segment.Sequence); at >= 0 {
		l.segments[at] = segment
		return nil
	}
	l.segments = append(l.segments, segment)
	return nil
}

func (l *segmentList) GetLiveSegment(_ context.Context, _ string, sequence int) (domain.LiveSegment, error) {
	if at := l.at(sequence); at >= 0 {
		return l.segments[at], nil
	}
	return domain.LiveSegment{}, domain.ErrLiveSegmentNotFound
}

func (l *segmentList) ListLiveSegments(context.Context, string) ([]domain.LiveSegment, error) {
	return slices.Clone(l.segments), nil
}

func (l *segmentList) MarkLiveSegmentUploaded(_ context.Context, _ string, sequence int, at time.Time) error {
	l.segments[l.at(sequence)].UploadedAt = at
	return nil
}

// jobRecorder is the real recorder with short limits.
type jobRecorder struct {
	*realRecording
	begins func()
}

func (r jobRecorder) Record(
	ctx context.Context, request ports.LiveRecordRequest, onSegment func(context.Context, domain.LiveSegment) error,
) (ports.LiveRecordResult, error) {
	if r.begins != nil {
		r.begins()
	}
	return r.runner.record(ctx, request, onSegment, r.limits)
}

// runJob runs the job of the stream that the site shows, the whole way with the
// real yt-dlp and ffmpeg.
func runJob(t *testing.T, recording *realRecording, begins func(), handOver func(string)) (app.Result, *growingArchive, string) {
	t.Helper()
	archive := &growingArchive{memoryArchive{files: map[string]string{}}}
	job := domain.Job{ID: "job", Kind: domain.JobLive, URL: recording.request.URL}
	archiver := &app.LiveArchiver{
		Job: job, Recorder: jobRecorder{recording, begins}, Resolver: twitch.Resolver{Site: recording.runner},
		Archive: archive, Segments: &segmentList{}, Items: plainItems{}, WorkDir: t.TempDir(), SegmentDuration: 10 * time.Second,
		Wait: func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		HandOver: func(_ context.Context, address string, _ time.Time) (bool, error) {
			handOver(address)
			return true, nil
		},
		OnWarning: func(err error) { t.Log("warning:", err) },
	}
	report, err := archiver.ArchiveMany(t.Context(), []string{job.URL}, app.Options{Collection: "test_collection"})
	if err != nil || len(report.Results) != 1 {
		t.Fatalf("report %+v, %v", report, err)
	}
	if report.Results[0].Status == app.StatusDone {
		archiver.OutcomeStored(t.Context()) // as the dispatcher does once the job is stored
	}
	return report.Results[0], archive, archiver.WorkDir
}

func requireEmpty(t *testing.T, dir string) {
	t.Helper()
	if left, err := os.ReadDir(dir); err != nil || len(left) > 0 {
		t.Errorf("files stay behind: %v, %v", left, err)
	}
}

func twitchWholeJob(t *testing.T, media string) {
	site, recording := irregularStream(t, media)
	site.stream.ads = map[int]bool{9: true, 10: true}
	result, archive, dir := runJob(t, recording, nil, func(address string) { t.Errorf("handed over to %s", address) })
	if result.Status != app.StatusDone || result.Identifier != "twitch-stream-"+twitchStream {
		t.Fatalf("result %s %s, %v", result.Status, result.Identifier, result.Err)
	}
	segments := 0
	for name := range archive.files {
		if strings.HasSuffix(name, ".mkv") {
			segments++
		}
	}
	var report recordingReport
	if err := json.Unmarshal([]byte(archive.files[twitchStream+".recording.json"]), &report); err != nil {
		t.Fatal(err)
	}
	if segments < 5 || len(archive.files) != segments+1 || report.Advertising != "removed" || len(report.Gaps) != 1 || report.Gaps[0].Reason != "advertising" {
		t.Errorf("%d segments, %d files, report %+v", segments, len(archive.files), report)
	}
	item := archive.item.Metadata
	if item.Get("title") != "What the stream is called" || item.Get("originalurl") != localChannel+"?stream="+twitchStream ||
		item.Get("channel") != localChannel || !strings.Contains(item.Get("notes"), "Recorded while it was live, from ") {
		t.Errorf("item %v", item)
	}
	requireEmpty(t, dir)
}

// Twitch lists the past broadcast only after the recording has begun.
func twitchHandOver(t *testing.T, media string) {
	site, recording := irregularStream(t, media)
	site.stream.total = 3000
	var handed []string
	result, archive, dir := runJob(t, recording, func() {
		site.mu.Lock()
		defer site.mu.Unlock()
		site.videos = []*localVideo{{id: "2966000003", streamID: twitchStream, started: site.started, stream: site.stream}}
	}, func(address string) { handed = append(handed, address) })
	if !errors.Is(result.Err, app.ErrLiveHandedOver) || !slices.Equal(handed, []string{"https://www.twitch.tv/videos/2966000003"}) {
		t.Errorf("result %s, %v, handed over %v", result.Status, result.Err, handed)
	}
	if site.asked("live "+twitchStream+"/0.ts") == 0 {
		t.Error("the recording had not begun")
	}
	if len(archive.files) > 0 {
		t.Errorf("published: %d files", len(archive.files))
	}
	requireEmpty(t, dir)
}
