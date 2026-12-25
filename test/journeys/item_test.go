//go:build journeys && linux

package journeys

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The functions in this file look at an item as a visitor of archive.org
// would. "done" on the screen proves nothing: what counts is that the video is
// there, whole and playable, and that nothing private is.

// checkItem fails the journey unless a video of YouTube is archived.
func checkItem(w *world, identifier, id string) {
	w.t.Helper()
	if err := w.itemError(identifier, id); err != nil {
		w.t.Errorf("%s: %v", identifier, err)
	}
}

// checkVideo is checkItem for a site that only knows the file.
func checkVideo(w *world, identifier, file string) {
	w.t.Helper()
	if err := w.videoError(identifier, file); err != nil {
		w.t.Errorf("%s: %v", identifier, err)
	}
}

// archived returns nil when a finished job gave the user what it promised, and
// otherwise what is missing. A job that says done although something is missing
// fails the journey in any case, also where a defect is known: that user would
// delete the original.
func (w *world) archived(settled job, check func() error) error {
	w.t.Helper()
	if settled.state != "done" {
		return fmt.Errorf("the job is %s", settled.state)
	}
	err := check()
	if err != nil {
		w.t.Errorf("the job says done, but %v", err)
	}
	return err
}

// itemError compares the item of a YouTube video with its page.
func (w *world) itemError(identifier, id string) error {
	w.t.Helper()
	problems := []error{w.videoError(identifier, id+".mp4")}
	w.archive.mu.Lock()
	defer w.archive.mu.Unlock()
	found := w.archive.items[identifier]
	if found == nil {
		return problems[0]
	}
	names := found.names()
	slices.Sort(names)
	want := []string{id + ".description", id + ".en.vtt", id + ".info.json", id + ".jpg", id + ".mp4"}
	if !slices.Equal(names, want) {
		problems = append(problems, fmt.Errorf("the files are %v, want %v", names, want))
	}
	page := w.site.videos[id]
	for key, want := range map[string]string{
		"title": page.title, "creator": "Journey Channel", "mediatype": "movies",
		"date": page.published.Format(time.DateOnly), "year": page.published.Format("2006"), "originalurl": watchURL(id),
		"channel": "https://www.youtube.com/@journeys",
	} {
		if got := strings.Join(found.metadata[key], "|"); got != want {
			problems = append(problems, fmt.Errorf("metadata %s = %q, want %q", key, got, want))
		}
	}
	for _, key := range []string{"description", "subject", "scanner", "collection"} {
		if len(found.metadata[key]) == 0 {
			problems = append(problems, fmt.Errorf("there is no metadata %s", key))
		}
	}
	return errors.Join(problems...)
}

// videoError tells what is wrong with an item that should hold the video
// called file. Something private in it fails the journey at once.
func (w *world) videoError(identifier, file string) error {
	w.t.Helper()
	w.archive.mu.Lock()
	defer w.archive.mu.Unlock()
	found := w.archive.items[identifier]
	if found == nil {
		return fmt.Errorf("archive.org has no item %s", identifier)
	}
	found.checkPrivate(w)
	video := found.file(file)
	if video == nil {
		return fmt.Errorf("archive.org has only %v, without %s", found.names(), file)
	}
	path, err := playable(w, video)
	if err != nil {
		return err
	}
	seconds, err := duration(path)
	if err == nil && math.Abs(seconds-mediaLength) > 0.5 {
		err = fmt.Errorf("%s lasts %.1f of %d seconds", file, seconds, mediaLength)
	}
	return errors.Join(err, found.unverified())
}

func (i *item) names() []string {
	names := make([]string, 0, len(i.files))
	for _, file := range i.files {
		names = append(names, file.name)
	}
	return names
}

func (i *item) file(name string) *storedFile {
	for _, file := range i.files {
		if file.name == name {
			return file
		}
	}
	return nil
}

// unverified tells which files the program never saw on archive.org. A PUT
// that was answered with 200 is a promise only; "done" needs the listing.
func (i *item) unverified() error {
	var missing []string
	for _, name := range i.names() {
		if !slices.Contains(i.listed, name) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("the program did not wait until archive.org listed %v", missing)
	}
	return nil
}

func (i *item) checkPrivate(w *world) {
	w.t.Helper()
	for _, file := range i.files {
		checkPrivate(w, file.name, file.body)
	}
	checkPrivate(w, "the metadata", []byte(fmt.Sprint(i.metadata)))
}

// checkPrivate fails when published content tells something about the user.
func checkPrivate(w *world, name string, content []byte) {
	w.t.Helper()
	for what, secret := range map[string]string{
		"the user's address": visitorAddress, "a local path": w.home, "the user's name": userName,
		"the access key": accessKey, "the secret key": secretKey, "a signature": "AJfQdSswRQIhAJ",
	} {
		if bytes.Contains(content, []byte(secret)) {
			w.t.Errorf("%s contains %s (%s)", name, what, secret)
		}
	}
}

// playable plays an uploaded video to its end, and returns where it is.
func playable(w *world, file *storedFile) (string, error) {
	path := filepath.Join(w.dir, "uploaded-"+file.name)
	if err := os.WriteFile(path, file.body, 0o600); err != nil {
		return "", err
	}
	tracks, err := inspect(path)
	if err != nil {
		return "", err
	}
	kinds := []string{}
	for _, track := range tracks {
		kinds = append(kinds, track.Kind+"/"+track.Codec)
	}
	slices.Sort(kinds)
	// The same codecs as on the site: nothing was converted.
	if !slices.Equal(kinds, []string{"audio/aac", "video/h264"}) {
		return "", fmt.Errorf("%s has the tracks %v", file.name, kinds)
	}
	return path, nil
}
