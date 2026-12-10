// Package ytdlp runs yt-dlp as an external process. It implements
// ports.Resolver (list the videos behind a link, read one video's metadata)
// and ports.Downloader (download one video at original quality without
// transcoding), and classifies yt-dlp failures into the domain sentinel
// errors (bot check, age gate, members-only, unavailable, unsupported URL).
//
// Arguments are passed directly to the process, never through a shell, and
// a "--" always separates options from the URL. Cancelling the context kills
// the whole process group, so ffmpeg and other helpers stop too.
package ytdlp
