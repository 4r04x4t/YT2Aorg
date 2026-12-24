// Package comments turns the comments yt-dlp fetched into the two forms an item
// holds: a "comments" list in the info.json, as yt-dlp itself writes it, and a
// self-contained, escaped HTML page for reading.
//
// Everything is streamed. A document of any size needs only the memory of its
// largest comment, which is bounded.
package comments
