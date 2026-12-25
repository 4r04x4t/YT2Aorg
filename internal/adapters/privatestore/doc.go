// Package privatestore keeps complete items in a folder of the server: videos
// that are not for everybody and may be published later or never (ADR-0018).
//
// Every item is a directory with the name it would have on archive.org:
//
//	private/youtube-dQw4w9WgXcQ/item.json   metadata, checksums, origin
//	private/youtube-dQw4w9WgXcQ/files/...   the files of the item
//
// An item is written to a draft directory first and gets its name when all its
// files are there, so an item that can be seen is complete. Nothing in this
// package sends anything anywhere.
package privatestore
