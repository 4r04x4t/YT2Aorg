package domain

// Metadata is the Internet Archive metadata of an item. A key may hold several
// values (for example more than one collection).
type Metadata map[string][]string

// Set replaces the values of key. Empty values are dropped; a key left without
// values is removed.
func (m Metadata) Set(key string, values ...string) {
	kept := values[:0:0]
	for _, v := range values {
		if v != "" {
			kept = append(kept, v)
		}
	}
	if len(kept) == 0 {
		delete(m, key)
		return
	}
	m[key] = kept
}

// Get returns the first value of key, or "" when the key is absent.
func (m Metadata) Get(key string) string {
	if values := m[key]; len(values) > 0 {
		return values[0]
	}
	return ""
}

// File is one local file that belongs to an item.
type File struct {
	// Name is the file name inside the item, e.g. "dQw4w9WgXcQ.webm".
	Name string
	// Path is the local path of the file.
	Path string
	// Size is the file size in bytes.
	Size int64
}

// Item is an Internet Archive item ready to be uploaded.
type Item struct {
	// Identifier is the item's unique name, e.g. "youtube-dQw4w9WgXcQ".
	Identifier string
	Metadata   Metadata
	Files      []File
}

// ExistingItem describes an item already present on the Internet Archive.
type ExistingItem struct {
	Identifier string
	// URL is the item's public page, https://archive.org/details/<identifier>.
	URL string
	// HasMedia reports whether the item contains at least one video or audio file.
	HasMedia bool
	// Sources are the addresses that the item names as its origin (originalurl).
	Sources []string
	// Collections are the collections the item is in.
	Collections []string
	// Files lists filenames already present in the item.
	Files []string
	// Originals lists the files that somebody uploaded, without the records and
	// derived files that the archive adds to every item.
	Originals []ArchivedFile
}

// ArchivedFile is one file as the Internet Archive lists it.
type ArchivedFile struct {
	Name string
	Size int64
	// MD5 is the checksum in hexadecimal form. It is empty while the archive has
	// not finished measuring the file; Size means nothing then either.
	MD5 string
}
