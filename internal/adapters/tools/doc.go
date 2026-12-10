// Package tools finds and installs the external programs YT2Aorg drives:
// yt-dlp, Deno (yt-dlp runs YouTube's JavaScript in it) and ffmpeg (lossless
// muxing). Managed copies live in <data>/bin and take precedence over the
// PATH. yt-dlp and Deno are downloaded from their official GitHub releases
// and verified against the release's SHA-256 checksums before they are made
// executable and atomically renamed into place. ffmpeg is not installed
// automatically; FFmpegHints returns the package-manager command per OS.
package tools
