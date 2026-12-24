// Package metadata turns yt-dlp's description of a video into an Internet
// Archive item in exactly the format tubeup uses: the same identifier, the
// same file names and the same metadata fields, so items made by YT2Aorg look
// like the existing tubeup archive and existing items are recognised.
//
// It also keeps private data of the uploader out of the item: IP addresses,
// temporary media addresses, account IDs, tokens, request headers and local
// paths are removed from the info.json document before it is uploaded, and from
// the links in the metadata fields. A video whose ID itself holds such data is
// refused, because the ID names the public item and its files.
package metadata
