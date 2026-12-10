// Package metadata turns yt-dlp's description of a video into an Internet
// Archive item in exactly the format tubeup uses: the same identifier, the
// same file names and the same metadata fields, so items made by YT2Aorg look
// like the existing tubeup archive and existing items are recognised.
//
// It also scrubs private data (IP addresses, cookies, local paths) from the
// info.json document before it is uploaded.
package metadata
