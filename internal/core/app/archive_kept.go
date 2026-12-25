package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// Keeping a download (ADR-0019)
//
// Twitch deletes past broadcasts, and one can take hours to fetch. What a queued
// job has downloaded of one therefore outlives its attempt: the server may stop
// while the chat is read or the files are uploaded, and an upload may fail. The
// download gets a directory with the name of the job. Once it is complete, a file
// in it says so. The next attempt goes on with it and does not ask the site, which
// may have deleted the video by then. The directory goes when the job ends.
//
// The note also says for whom the video was when it was downloaded. That is the best
// knowledge there is later, and it counts like the metadata of a new download: what
// everybody could see may be published, also when the site has closed or deleted the
// video since. For a video that was closed, the choices and confirmations of the next
// attempt decide again (ADR-0018).
//
// The archive has the video only when it lists it. Until then the download stays, also
// when every file was accepted, and so does that of a job that failed or was blocked:
// somebody can repeat the job, and the site may have nothing to download any more. Two
// job lists can share a work directory, so a directory of a job that this list does not
// know is never deleted.

const (
	keptPrefix = "yt2aorg-kept-"
	// keptFile describes a complete download, and keptPart marks one that
	// yt-dlp can continue.
	keptFile = ".yt2aorg-download.json"
	keptPart = ".yt2aorg-part"
	// keptList names the job list that a directory belongs to, and keptEnded marks the
	// download of a job that does not go on by itself.
	keptList  = ".yt2aorg-list"
	keptEnded = ".yt2aorg-ended"
	// keptAfterEnd is how long such a download stays.
	keptAfterEnd = 30 * 24 * time.Hour
	// keptSweep is how often the directories of ended jobs are looked for.
	keptSweep = 10 * time.Minute
	// roomRecheck is the wait of a video for the room that such a download takes.
	roomRecheck = 10 * time.Minute
)

// roomTakenError is domain.ErrNeedsSpace for a video that fits as soon as the downloads
// are uploaded that wait for the next attempt of their jobs.
type roomTakenError struct{ error }

func (e *roomTakenError) Unwrap() error { return e.error }

// keptDownload is a complete download of an earlier attempt.
type keptDownload struct {
	dir   string
	size  int64
	files ports.Download
}

// keptNote is the content of keptFile. The info.json in the directory is free of
// private data by then, and holds what is not here.
type keptNote struct {
	Info     domain.Info `json:"info"`
	StreamID string      `json:"stream_id,omitempty"`
	// Audience is for whom the video was, by the rules and not only by the metadata:
	// often a refusal is all that tells it. It is in yt-dlp's words, "" for a video
	// that was open although the site did not say so.
	Audience string     `json:"audience"`
	InfoFile string     `json:"info_file"`
	Files    []keptName `json:"files"`
}

type keptName struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// keptDir is the directory of a job's download, or "" when nothing is kept.
func (a *Archiver) keptDir(opts Options) string {
	if opts.KeepAs == "" || !filepath.IsLocal(opts.KeepAs) || filepath.Base(opts.KeepAs) != opts.KeepAs {
		return ""
	}
	return filepath.Join(a.WorkDir, keptPrefix+opts.KeepAs)
}

// downloaded returns the complete download of the video with that ID which an earlier
// attempt has made, or nil.
func (a *Archiver) downloaded(opts Options, id string) *keptDownload {
	dir := a.keptDir(opts)
	if dir == "" {
		return nil
	}
	found, err := readKept(dir)
	if err != nil || found.files.Info.ID != id {
		return nil // the video is downloaded again
	}
	return found
}

// hasDownload reports a job whose video is on the disk already, as far as its note
// tells.
func (a *Archiver) hasDownload(opts Options) bool {
	dir := a.keptDir(opts)
	return dir != "" && fileExists(filepath.Join(dir, keptFile))
}

// keptBytes is what the downloads in workDir take that wait for the next attempt of
// their jobs. Nobody can wait for the room of the others.
func keptBytes(workDir string) uint64 {
	entries, err := os.ReadDir(workDir)
	if err != nil {
		return 0
	}
	var total uint64
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), keptPrefix) || fileExists(filepath.Join(workDir, entry.Name(), keptEnded)) {
			continue
		}
		if size, err := dirSize(filepath.Join(workDir, entry.Name())); err == nil {
			total += uint64(size) // #nosec G115 -- not negative
		}
	}
	return total
}

func readKept(dir string) (*keptDownload, error) {
	raw, err := os.ReadFile(filepath.Join(dir, keptFile)) // #nosec G304 -- fixed name in the private work directory
	if err != nil {
		return nil, err
	}
	var note keptNote
	if err := json.Unmarshal(raw, &note); err != nil {
		return nil, err
	}
	kept := &keptDownload{dir: dir, files: ports.Download{Info: note.Info}}
	kept.files.Info.StreamID = note.StreamID
	if note.Audience != "" {
		kept.files.Info.Availability = note.Audience
	}
	for _, file := range note.Files {
		path := filepath.Join(dir, filepath.Base(file.Name))
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() != file.Size {
			return nil, fmt.Errorf("%s has changed", file.Name)
		}
		if file.Name == note.InfoFile {
			if kept.files.Info.Raw, err = os.ReadFile(path); err != nil { // #nosec G304 -- file of the download
				return nil, err
			}
		}
		kept.size += file.Size
		kept.files.Files = append(kept.files.Files, domain.File{Name: file.Name, Path: path, Size: file.Size})
	}
	if len(kept.files.Files) == 0 || len(kept.files.Info.Raw) == 0 {
		return nil, errors.New("the download is not complete")
	}
	return kept, nil
}

// noteDownload notes that a download is complete and for whom the video was. The files
// are written to the disk first, so that the note is right after a power failure, too.
func noteDownload(dir string, dl ports.Download, audience access.Audience) error {
	note := keptNote{Info: dl.Info, StreamID: dl.Info.StreamID, Audience: audience.String()}
	for _, file := range dl.Files {
		if err := syncFile(file.Path); err != nil {
			return err
		}
		if strings.HasSuffix(file.Name, infoJSONSuffix) {
			note.InfoFile = file.Name
		}
		note.Files = append(note.Files, keptName{Name: file.Name, Size: file.Size})
	}
	raw, err := json.Marshal(note)
	if err != nil {
		return fmt.Errorf("describe the download: %w", err)
	}
	draft := filepath.Join(dir, keptFile+".new")
	if err := os.WriteFile(draft, raw, 0o600); err != nil {
		return fmt.Errorf("describe the download: %w", err)
	}
	if err := errors.Join(syncFile(draft), os.Rename(draft, filepath.Join(dir, keptFile))); err != nil {
		return fmt.Errorf("describe the download: %w", err)
	}
	return nil
}

func syncFile(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0) // #nosec G304 -- file in our own work directory
	if err != nil {
		return fmt.Errorf("save %s: %w", filepath.Base(path), err)
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return fmt.Errorf("save %s: %w", filepath.Base(path), err)
	}
	return nil
}

// transferDir is the work directory of one attempt.
type transferDir struct {
	path string
	// lasting reports a directory that later attempts can use.
	lasting bool
	// remove deletes any other directory.
	remove func() error
}

// openTransferDir creates the work directory of a video, or returns the one that
// an earlier attempt left. Of an incomplete download only the media is used that
// yt-dlp can continue.
func (a *Archiver) openTransferDir(base string, opts Options) (transferDir, error) {
	path := a.keptDir(opts)
	if path == "" || base != a.WorkDir || !opts.lasting {
		path, remove, err := a.createTransferDir(base)
		return transferDir{path: path, remove: remove}, err
	}
	dir := transferDir{path: path, lasting: true}
	switch {
	case opts.kept != nil:
		if err := os.Remove(filepath.Join(path, keptEnded)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return transferDir{}, err
		}
	case fileExists(filepath.Join(path, keptPart)) && !fileExists(filepath.Join(path, keptFile)):
		if err := dropSideFiles(path); err != nil {
			return transferDir{}, err
		}
	default:
		if err := errors.Join(os.RemoveAll(path), os.MkdirAll(path, 0o700)); err != nil {
			return transferDir{}, err
		}
	}
	return dir, os.WriteFile(filepath.Join(path, keptList), []byte(a.JobList), 0o600)
}

// dropSideFiles deletes everything but the media that yt-dlp continues.
func dropSideFiles(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if name := entry.Name(); strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".ytdl") {
			continue
		}
		err = errors.Join(err, os.RemoveAll(filepath.Join(dir, entry.Name())))
	}
	return err
}

// close deletes the directory unless another attempt can use it.
func (d transferDir) close(ctx context.Context, res Result, opts Options) {
	complete := fileExists(filepath.Join(d.path, keptFile))
	switch {
	case !d.lasting:
		_ = d.remove() // the next start repeats what fails
		return
	case complete && (ctx.Err() != nil || opts.comesBack(res)):
		return
	case complete && res.Status != StatusDone && res.Status != StatusSkipped:
		markEnded(d.path) // a retry goes on with it
		return
	case !complete && ctx.Err() == nil && opts.comesBack(res) && errors.Is(res.Err, domain.ErrIncompleteDownload):
		// yt-dlp has ended by itself, so its notes about the pieces are right.
		if os.WriteFile(filepath.Join(d.path, keptPart), nil, 0o600) == nil {
			return
		}
	}
	_ = os.RemoveAll(d.path)
}

// markEnded notes that nobody has to wait for the room of a download. The mark also
// tells since when.
func markEnded(dir string) {
	if mark := filepath.Join(dir, keptEnded); !fileExists(mark) {
		_ = os.WriteFile(mark, nil, 0o600)
	}
}

// dropKept deletes the download of a job whose video turned out to be archived
// without it.
func (a *Archiver) dropKept(ctx context.Context, opts Options, report Report) {
	dir := a.keptDir(opts)
	if dir == "" || ctx.Err() != nil || len(report.Results) != 1 {
		return
	}
	if status := report.Results[0].Status; status == StatusDone || status == StatusSkipped {
		_ = os.RemoveAll(dir)
	}
}

// comesBack reports whether the job of a failed attempt goes on by itself.
func (o Options) comesBack(res Result) bool {
	var pending *UploadPendingError
	_, held := serverProblemOf(res.Err)
	switch {
	case held, errors.Is(res.Err, domain.ErrDataCap), errors.Is(res.Err, domain.ErrUploadsHeld), errors.As(res.Err, &pending):
		return true // the job waits, and that is no failed attempt
	default:
		return res.Status == StatusFailed && (o.LastAttempt == nil || !o.LastAttempt())
	}
}

// expires reports a video that its site deletes after some time.
func expires(info domain.Info) bool { return !BroadcastStart(info).IsZero() }

// claimKept reserves the transfer of a download that is on the disk already.
func (a *Archiver) claimKept(ctx context.Context, kept *keptDownload) (claim, error) {
	return waitClaim(ctx, func() (claim, <-chan struct{}, error) {
		c := &a.claims
		c.mu.Lock()
		defer c.mu.Unlock()
		c.init()
		if err := a.checkBudget(ctx, kept.size, c.data); err != nil {
			return claim{}, c.changed, err
		}
		return c.add(a.WorkDir, need{data: kept.size, known: true}), nil, nil
	})
}

// KeptDownloads deletes the downloads of jobs that ended without using them, for
// example because the user cancelled the job while it waited.
type KeptDownloads struct {
	WorkDir string
	// List names the job list behind Jobs, like Archiver.JobList.
	List string
	Jobs interface {
		Get(ctx context.Context, id string) (domain.Job, error)
	}
	// Now returns the current time; nil means time.Now.
	Now   func() time.Time
	OnErr func(error)
	// OnRemoved, when set, is told about every download that was deleted, and
	// OnForeign about one whose job this list does not know. Only a person can decide
	// about that one.
	OnRemoved, OnForeign func(KeptDownload)
}

// KeptDownload is the directory with the download of a job.
type KeptDownload struct {
	Job, Path string
	Size      int64
}

// Of returns the complete download of a job; found is false when there is none.
func (k KeptDownloads) Of(job string) (kept KeptDownload, found bool) {
	path := filepath.Join(k.WorkDir, keptPrefix+job)
	if job == "" || filepath.Base(job) != job || !fileExists(filepath.Join(path, keptFile)) {
		return KeptDownload{}, false
	}
	return describeKept(job, path), true
}

func describeKept(job, path string) KeptDownload {
	size, err := dirSize(path)
	if err != nil {
		size = 0 // it is only shown
	}
	return KeptDownload{Job: job, Path: path, Size: size}
}

// Ready returns the IDs of the jobs whose download is complete.
func (k KeptDownloads) Ready() []string {
	entries, err := os.ReadDir(k.WorkDir)
	if err != nil {
		return nil // then nobody can go on with one either
	}
	var jobs []string
	for _, entry := range entries {
		id, ok := strings.CutPrefix(entry.Name(), keptPrefix)
		if ok && fileExists(filepath.Join(k.WorkDir, entry.Name(), keptFile)) {
			jobs = append(jobs, id)
		}
	}
	return jobs
}

// Run looks at once and then from time to time until ctx ends.
func (k KeptDownloads) Run(ctx context.Context) error {
	ticker := time.NewTicker(keptSweep)
	defer ticker.Stop()
	told := map[string]bool{}
	if tell := k.OnForeign; tell != nil {
		k.OnForeign = func(kept KeptDownload) {
			if !told[kept.Path] {
				tell(kept)
			}
			told[kept.Path] = true
		}
	}
	for {
		if err := k.Sweep(ctx); err != nil && ctx.Err() == nil && k.OnErr != nil {
			k.OnErr(err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Sweep deletes what no job of this list needs any more.
func (k KeptDownloads) Sweep(ctx context.Context) error {
	entries, err := os.ReadDir(k.WorkDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look for kept downloads: %w", err)
	}
	var problems error
	for _, entry := range entries {
		id, ok := strings.CutPrefix(entry.Name(), keptPrefix)
		if !ok || !entry.IsDir() {
			continue
		}
		problems = errors.Join(problems, k.review(ctx, id, filepath.Join(k.WorkDir, entry.Name())))
	}
	return problems
}

// review decides about the directory of one job.
func (k KeptDownloads) review(ctx context.Context, id, path string) error {
	job, err := k.Jobs.Get(ctx, id)
	unknown := errors.Is(err, domain.ErrJobNotFound)
	if err != nil && !unknown {
		return fmt.Errorf("look for the job of a kept download: %w", err)
	}
	switch {
	case unknown && k.ours(path) && k.endedLongAgo(path):
		// The job was deleted from the list, see server.retention.
	case unknown || !k.ours(path):
		// Another program may be uploading it, or the job list was put back from a
		// copy that is older than the job.
		if k.OnForeign != nil {
			k.OnForeign(describeKept(id, path))
		}
		return nil
	case observedJobAtWork(job):
		return nil
	case k.repeatable(job, path):
		markEnded(path)
		return nil
	}
	kept := describeKept(id, path)
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	if k.OnRemoved != nil {
		k.OnRemoved(kept)
	}
	return nil
}

// ours reports a directory of this very job list, and not of a copy of it. One without a
// name was made by an earlier version.
func (k KeptDownloads) ours(path string) bool {
	list, err := os.ReadFile(filepath.Join(path, keptList)) // #nosec G304 -- fixed name in the private work directory
	return err != nil || len(list) == 0 || string(list) == k.List
}

// repeatable reports a job that has not archived its video and can be repeated with the
// complete download.
func (k KeptDownloads) repeatable(job domain.Job, path string) bool {
	switch job.State {
	case domain.JobFailed, domain.JobBlocked, domain.JobNeedsSession:
		return fileExists(filepath.Join(path, keptFile)) && !k.endedLongAgo(path)
	default:
		return false
	}
}

func (k KeptDownloads) endedLongAgo(path string) bool {
	now := time.Now
	if k.Now != nil {
		now = k.Now
	}
	mark, err := os.Stat(filepath.Join(path, keptEnded))
	return err == nil && now().Sub(mark.ModTime()) >= keptAfterEnd
}
