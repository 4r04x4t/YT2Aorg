// Package ytdlp runs yt-dlp as an external process. It implements
// ports.Resolver (list the videos behind a link, read one video's metadata)
// and ports.Downloader (download one video at original quality without
// transcoding), and classifies yt-dlp failures into the domain sentinel
// errors (bot check, age gate, members-only, unavailable, unsupported URL,
// missing channel section).
//
// A download counts as complete only when every media file yt-dlp selected is
// whole. yt-dlp exits with status 0 after it skipped a stream that is too
// large or could not join two streams, so the runner makes it report each file
// that it selects and finishes, and compares them. The size limit is enforced
// here as well, because yt-dlp ignores its own for media served in fragments.
// Side files are different: a subtitle or thumbnail that cannot be fetched is
// left out with a warning.
//
// Arguments are passed directly to the process, never through a shell, and
// a "--" always separates options from the URL. Session files (cookies, proxy)
// are private copies that exist only while yt-dlp runs; what a killed process
// left behind is removed by a later call. Cancelling the context kills the
// whole process group, so ffmpeg and other helpers stop too.
package ytdlp
