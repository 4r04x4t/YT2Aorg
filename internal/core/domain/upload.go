package domain

import (
	"path"
	"slices"
	"strings"
	"time"
)

// maxJournalFiles bounds an UploadJournal, and with it the size of the job
// that holds it. An ordinary item has fewer than twenty files.
const maxJournalFiles = 500

// UploadJournal records what a job sends to an archive item: it names every
// file, with its content, before the file is sent. Files found in the item later
// can be compared with it, which proves an item that did not exist before to be
// the job's own work.
//
// A journal is a value. Its methods return a changed copy, so one that was
// handed out never changes.
type UploadJournal struct {
	// Identifier is the item the job creates or completes.
	Identifier string `json:"identifier"`
	// Names lists the files the finished item holds.
	Names []string `json:"names,omitempty"`
	// Files are the files that were about to be sent, oldest first, those of
	// earlier attempts included.
	Files []SentFile `json:"files,omitempty"`
	// More is set while the upload has files to send after the newest one.
	More bool `json:"more,omitempty"`
	// Extras is what the upload holds next to the video, and Missing says in
	// words what was wanted and is not there. The attempt that finds the item
	// complete may not have fetched anything itself.
	Extras  ExtrasReport `json:"extras,omitzero"`
	Missing string       `json:"missing,omitempty"`
}

// SentFile is one file as it was sent to the Internet Archive.
type SentFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	// MD5 is the checksum in hexadecimal form.
	MD5 string `json:"md5"`
	// At is when the file was about to be sent. It is zero when nobody waits
	// for the file any more, see Retried.
	At time.Time `json:"at,omitzero"`
	// Accepted reports that the archive confirmed it received the file. A file
	// without it may still have arrived, because the confirmation can get lost.
	Accepted bool `json:"accepted,omitempty"`
	// Unanswered reports that the archive was given every byte of the file, and that its
	// answer is not known. It is stored right before the last bytes are sent, so that
	// not even a crash at that moment lets the file be sent a second time.
	Unanswered bool `json:"unanswered,omitempty"`
	// Listed reports that the item was seen to hold the file.
	Listed bool `json:"listed,omitempty"`
}

// Announce returns the journal with file added as the next one to be sent.
// When the journal is full, the oldest entry is dropped. An item that still holds that
// file can then no longer be recognised.
func (j UploadJournal) Announce(file SentFile) UploadJournal {
	files := make([]SentFile, 0, len(j.Files)+1)
	for _, known := range j.Files {
		if !known.holds(file.Name, file.Size, file.MD5) {
			files = append(files, known)
		}
	}
	files = append(files, file)
	j.Files = files[max(len(files)-maxJournalFiles, 0):]
	return j
}

// HandOver returns the journal with the newest entry marked as sent whole, with an
// answer that is not known.
func (j UploadJournal) HandOver() UploadJournal {
	return j.changeNewest(func(file *SentFile) { file.Unanswered = true })
}

// TurnDown returns the journal after the archive has answered the newest file with an
// error: it does not have it.
func (j UploadJournal) TurnDown() UploadJournal {
	return j.changeNewest(func(file *SentFile) { file.Unanswered = false })
}

// Accept returns the journal with the newest entry marked as received by the
// archive.
func (j UploadJournal) Accept() UploadJournal {
	return j.changeNewest(func(file *SentFile) { file.Unanswered, file.Accepted = false, true })
}

func (j UploadJournal) changeNewest(change func(*SentFile)) UploadJournal {
	if len(j.Files) == 0 {
		return j
	}
	j.Files = slices.Clone(j.Files)
	change(&j.Files[len(j.Files)-1])
	return j
}

// Delivered reports whether the last upload sent all of its files, and the
// archive confirmed each of them. While an upload runs, the newest entry has no
// confirmation yet, or More is set.
func (j UploadJournal) Delivered() bool {
	return j.SentWhole() && j.Files[len(j.Files)-1].Accepted
}

// SentWhole is Delivered, or that only the answer to the last file is unknown. In both
// cases there is nothing to send before the item was looked at.
func (j UploadJournal) SentWhole() bool {
	return !j.More && len(j.Files) > 0 && j.Files[len(j.Files)-1].MayHaveArrived()
}

// Observe returns the journal after a look at the item's files at the time now,
// and whether that changed anything. Entries of files that the item holds are
// marked as listed. An entry with a later time than now was written while the
// clock was wrong; it gets the time now, so that no wait depends on that clock.
func (j UploadJournal) Observe(files []ArchivedFile, now time.Time) (UploadJournal, bool) {
	changed := false
	entries := slices.Clone(j.Files)
	for i := range entries {
		entry := &entries[i]
		if entry.At.After(now) {
			entry.At, changed = now, true
		}
		if !entry.Listed && slices.ContainsFunc(files, func(f ArchivedFile) bool { return entry.holds(f.Name, f.Size, f.MD5) }) {
			entry.Listed, changed = true, true
		}
	}
	j.Files = entries
	return j, changed
}

// Retried returns the journal for an attempt that the user asked for. A file
// that was listed before and is missing now was removed on purpose, so nobody
// waits for it. finished tells that the job was done, which means that every
// file had been listed.
func (j UploadJournal) Retried(finished bool) UploadJournal {
	j.Files = slices.Clone(j.Files)
	for i := range j.Files {
		if finished || j.Files[i].Listed {
			j.Files[i].At = time.Time{}
		}
	}
	return j
}

// SentAfter returns the journal without the files that were sent before that time. The
// owner has asked then to send again what the archive did not list.
func (j UploadJournal) SentAfter(at time.Time) UploadJournal {
	j.Files = slices.DeleteFunc(slices.Clone(j.Files), func(file SentFile) bool { return !file.At.After(at) })
	return j
}

// Awaited returns the files, newest first, that the archive has or may have and that
// are not listed.
func (j UploadJournal) Awaited(listed []ArchivedFile) []SentFile {
	var awaited []SentFile
	for _, sent := range slices.Backward(j.Files) {
		if sent.MayHaveArrived() && !slices.ContainsFunc(listed, func(f ArchivedFile) bool { return f.Name == sent.Name }) {
			awaited = append(awaited, sent)
		}
	}
	return awaited
}

// Mentions reports whether the job was about to send a file with this name.
func (j UploadJournal) Mentions(name string) bool {
	return slices.ContainsFunc(j.Files, func(f SentFile) bool { return f.Name == name })
}

// Holds reports whether the job was about to send a file with this name and
// content.
func (j UploadJournal) Holds(name string, size int64, md5 string) bool {
	return slices.ContainsFunc(j.Files, func(f SentFile) bool { return f.holds(name, size, md5) })
}

// MayHaveArrived reports a file that the archive has or may have, so nobody sends it
// again without the word of its owner.
func (f SentFile) MayHaveArrived() bool { return f.Accepted || f.Unanswered }

func (f SentFile) holds(name string, size int64, md5 string) bool {
	return f.Name == name && f.Size == size && strings.EqualFold(f.MD5, md5)
}

// IsMediaFile reports whether name ends like a video or audio file.
func IsMediaFile(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".mp4", ".m4v", ".webm", ".mkv", ".mov", ".avi", ".flv", ".3gp", ".ts", ".mpg",
		".mpeg", ".ogv", ".wmv", ".m4a", ".mp3", ".ogg", ".oga", ".opus", ".flac", ".wav",
		".aac", ".weba", ".wma":
		return true
	}
	return false
}

// SentUpload is what a job or a command has sent to an item, as a queue remembers it.
type SentUpload struct {
	// Job is the job that sent it, "" for a command.
	Job string
	// Goes tells that this job goes on by itself.
	Goes    bool
	Journal UploadJournal
}

// SentItem tells that files were sent to an item which archive.org did not list yet.
type SentItem struct {
	// Job is the job that sent them, "" for a command.
	Job string    `json:"job"`
	At  time.Time `json:"at"`
}

// RememberedRefusal is a Refusal as a queue keeps it.
type RememberedRefusal struct {
	Refusal
	// Holds tells that it still stops the queue.
	Holds bool
	At    time.Time
}

// Refusal is what is remembered about an upload that the Internet Archive
// refused. Nothing is sent to that item again until its owner asks for it.
type Refusal struct {
	Identifier string
	// Spam tells that the archive's spam check refused it.
	Spam bool
	// Message is what the archive said, which its staff wants to be sent.
	Message string
}
