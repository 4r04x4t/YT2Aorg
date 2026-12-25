package wire

import (
	"context"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/ytdlp"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/links"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
	"github.com/4r04x4t/YT2Aorg/internal/core/twitch"
)

// siteRunner is yt-dlp with what the program knows about Twitch. Links to other
// sites reach yt-dlp unchanged, and so do all methods that are not here.
type siteRunner struct {
	*ytdlp.Runner
	twitch twitch.Resolver
}

func newSiteRunner(runner *ytdlp.Runner, cfg config.Config, now func() time.Time) siteRunner {
	return siteRunner{Runner: runner, twitch: twitch.Resolver{
		Site: runner, RecordRunning: cfg.Twitch.Live == config.TwitchRecord, Now: now,
	}}
}

// Entries implements ports.Resolver.
func (r siteRunner) Entries(ctx context.Context, url string, opts domain.FetchOptions) ([]ports.Entry, error) {
	return r.twitch.Entries(ctx, url, opts)
}

// Probe implements ports.Resolver.
func (r siteRunner) Probe(ctx context.Context, url string, opts domain.FetchOptions) (domain.Info, error) {
	return r.twitch.Probe(ctx, url, opts)
}

// CheckChannel tells whether Twitch knows a channel.
func (r siteRunner) CheckChannel(ctx context.Context, login string, opts domain.FetchOptions) error {
	return r.twitch.CheckChannel(ctx, login, opts)
}

// checkTwitchChannel asks a resolver that may know Twitch. One that does not has no
// objection.
func checkTwitchChannel(ctx context.Context, resolver ports.Resolver, login string, opts domain.FetchOptions) error {
	checker, ok := resolver.(interface {
		CheckChannel(ctx context.Context, login string, opts domain.FetchOptions) error
	})
	if !ok {
		return nil
	}
	return checker.CheckChannel(ctx, login, opts)
}

// CheckChannel implements the question of the channel manager for a command.
func (r *lazyResolver) CheckChannel(ctx context.Context, login string, opts domain.FetchOptions) error {
	resolver, err := r.get(ctx)
	if err != nil {
		return err
	}
	return checkTwitchChannel(ctx, resolver, login, opts)
}

// KeptVideo finds the public past broadcast of a stream that is recorded.
func (r siteRunner) KeptVideo(ctx context.Context, stream domain.Info, opts domain.FetchOptions) (domain.Info, bool, error) {
	return r.twitch.KeptVideo(ctx, stream, opts)
}

// Download implements ports.Downloader.
func (r siteRunner) Download(ctx context.Context, url, dir string, opts domain.FetchOptions) (ports.Download, error) {
	if _, ok := links.Twitch(url); !ok {
		return r.Runner.Download(ctx, url, dir, opts)
	}
	result, err := downloadTwitch(ctx, r.twitch, opts, func(opts domain.FetchOptions) (ports.Download, error) {
		return r.Runner.Download(ctx, url, dir, opts)
	})
	if err != nil {
		return result, err
	}
	return result, r.checkLength(ctx, result, opts)
}

// DownloadProbed implements ports.ProbedDownloader. The metadata of a Twitch video is
// not used again: its links carry the login that has read it, so they would hide that
// the video is not public.
func (r siteRunner) DownloadProbed(
	ctx context.Context, url string, info domain.Info, dir string, opts domain.FetchOptions,
) (ports.Download, error) {
	if _, ok := links.Twitch(url); !ok {
		return r.Runner.DownloadProbed(ctx, url, info, dir, opts)
	}
	return r.Download(ctx, url, dir, opts)
}

// Details implements ports.DetailsFetcher. What belongs to a recorded Twitch stream is
// fetched like the stream, without the user's login.
func (r siteRunner) Details(ctx context.Context, request ports.DetailsRequest) (ports.Download, error) {
	if _, ok := links.Twitch(request.URL); !ok {
		return r.Runner.Details(ctx, request)
	}
	request.Fetch = withoutLogin(request.Fetch)
	result, err := r.Runner.Details(ctx, request)
	if err != nil {
		return result, err
	}
	result.Info = r.twitch.Describe(ctx, result.Info, false, request.Fetch)
	return result, nil
}

func withoutLogin(fetch domain.FetchOptions) domain.FetchOptions {
	fetch.CookiesFile, fetch.Session = "", domain.SessionRef{}
	return fetch
}

// checkLength makes sure that the files hold all of a broadcast. When ffmpeg cannot
// tell how long a file is, yt-dlp's word counts, which fetched every piece.
func (r siteRunner) checkLength(ctx context.Context, result ports.Download, opts domain.FetchOptions) error {
	var shortest time.Duration
	for _, file := range result.Files {
		if !domain.IsMediaFile(file.Name) {
			continue
		}
		length, err := r.MediaLength(ctx, file.Path)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && length > 0 && (shortest == 0 || length < shortest) {
			shortest = length
		}
	}
	return r.twitch.CheckLength(ctx, result.Info, shortest, opts)
}

// downloadTwitch uses the login only for a video that Twitch refuses to everybody
// else, and describes the video as a probe does.
func downloadTwitch(
	ctx context.Context, resolver twitch.Resolver, opts domain.FetchOptions, download func(domain.FetchOptions) (ports.Download, error),
) (ports.Download, error) {
	result, login, err := twitch.WithLoginIfNeeded(opts, download)
	if err != nil {
		return result, err
	}
	result.Info = resolver.Describe(ctx, result.Info, login, opts)
	return result, nil
}

// Record implements ports.LiveRecorder. A Twitch stream is recorded without the
// user's login: whatever the recorder receives is then public, also when the
// channel closes the stream to others in the middle.
func (r siteRunner) Record(
	ctx context.Context, request ports.LiveRecordRequest, onSegment func(context.Context, domain.LiveSegment) error,
) (ports.LiveRecordResult, error) {
	return r.Runner.Record(ctx, withoutTwitchLogin(request), onSegment)
}

func withoutTwitchLogin(request ports.LiveRecordRequest) ports.LiveRecordRequest {
	if _, ok := links.Twitch(request.URL); ok || twitch.FromHere(request.Info.Extractor) {
		request.Fetch = withoutLogin(request.Fetch)
	}
	return request
}

// twitchArchive is the Internet Archive with what the program knows about Twitch:
// a stream that was recorded while it ran has an item with the number of the
// stream, and its past broadcast is not archived again.
type twitchArchive struct{ *iarchive.Client }

// Find implements ports.Archive.
func (a twitchArchive) Find(ctx context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	item, found, err := a.Client.Find(ctx, info)
	if err != nil || found || info.StreamID == "" || !twitch.IsVideo(info) {
		return item, found, err
	}
	stream := domain.Info{ID: info.StreamID, Extractor: twitch.ExtractorStream}
	if login := twitch.BroadcastOfInfo(info).Login; login != "" {
		stream.WebpageURL = links.TwitchStreamURL(login, info.StreamID)
	}
	recorded, found, err := a.FindOwn(ctx, stream)
	if err != nil {
		return domain.ExistingItem{}, false, fmt.Errorf("look for a recording of the stream: %w", err)
	}
	// An item without footage is what an interrupted recording left behind, and one
	// with a part of the stream is no reason to leave out the whole broadcast.
	if !found || !recorded.HasMedia || app.UnfinishedRecording(recorded) {
		return domain.ExistingItem{}, false, nil
	}
	return recorded, true, nil
}

// handOver creates jobs for the videos that Twitch keeps of recorded streams.
// accepted is false when the job exists but is blocked: nobody would archive the
// stream then. The options are those of the recording job.
func handOver(jobs ports.JobStore, recording domain.Job) func(context.Context, string, time.Time) (bool, error) {
	if jobs == nil {
		return nil
	}
	return func(ctx context.Context, address string, began time.Time) (accepted bool, err error) {
		job, err := jobs.Enqueue(ctx, domain.Job{
			URL: address, Kind: domain.JobVideo, NotBefore: began,
			Options: recording.Options, UserID: recording.UserID, ChatID: recording.ChatID,
		})
		if err != nil {
			return false, err
		}
		return job.State != domain.JobBlocked, nil
	}
}
