// Package links turns any link a user may paste (a YouTube video, playlist,
// channel, channel section, clip or post in any of its URL forms, or a link
// to another site) into a canonical Target that the rest of YT2Aorg can pass
// to yt-dlp. It does no network I/O: resolving a handle to its permanent
// channel ID is the resolver's job.
package links
