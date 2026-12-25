package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

var testVideo = video{ID: "abc", Extractor: "youtube", Title: "A <b> title", WebpageURL: "https://www.youtube.com/watch?v=abc", CommentCount: 2}

const two = `{"id":"abc","extractor":"youtube","comments":[
	{"id":"c1","text":"first","author":"@a","timestamp":1766600000,"parent":"root"},
	{"id":"c1.1","text":"answer","author":"@b","timestamp":1766600100,"parent":"c1"}],"comment_count":2}`

// written returns what write made of two comments: the data and the page.
func written(t *testing.T) (data, page string) {
	t.Helper()
	limits := domain.CommentOptions{Mode: domain.CommentsAll}
	files, report, err := write(t.TempDir(), "abc", testVideo, []byte(two), limits, time.Unix(1766700000, 0))
	if err != nil || report.Count != 2 || len(files) != 2 {
		t.Fatalf("files %v, report %+v, err %v", files, report, err)
	}
	var content [2]string
	for i, name := range []string{"abc.comments.json", "abc.comments.html"} {
		raw, err := os.ReadFile(files[i].Path)
		if err != nil {
			t.Fatal(err)
		}
		if files[i].Name != name || files[i].Size != int64(len(raw)) {
			t.Errorf("file %d is %q with %d bytes, want %q with %d", i, files[i].Name, files[i].Size, name, len(raw))
		}
		content[i] = string(raw)
	}
	return content[0], content[1]
}

func TestWriteMakesTheData(t *testing.T) {
	data, _ := written(t)
	var doc struct {
		ID           string
		WebpageURL   string `json:"webpage_url"`
		CommentCount int    `json:"comment_count"`
		Comments     []struct{ ID, Text string }
	}
	if err := json.Unmarshal([]byte(data), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.ID != "abc" || doc.WebpageURL != testVideo.WebpageURL || doc.CommentCount != 2 || len(doc.Comments) != 2 || doc.Comments[1].Text != "answer" {
		t.Errorf("data = %+v", doc)
	}
}

func TestWriteMakesThePage(t *testing.T) {
	_, page := written(t)
	for _, want := range []string{"A &lt;b&gt; title", "first", "answer"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

func TestWriteRefusesWhatShouldNotBeAdded(t *testing.T) {
	for name, tt := range map[string]struct {
		document string
		want     error
	}{
		"no comment section": {`{"id":"abc","extractor":"youtube"}`, errNoComments},
		"nobody commented":   {`{"id":"abc","extractor":"youtube","comments":[],"comment_count":0}`, errNoComments},
		"another video":      {strings.Replace(two, `"id":"abc"`, `"id":"xyz"`, 1), errOther},
		"ended early":        {strings.Replace(two, `,"comment_count":2`, "", 1), domain.ErrIncompleteDownload},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			_, _, err := write(dir, "abc", testVideo, []byte(tt.document), domain.CommentOptions{Mode: domain.CommentsAll}, time.Now())
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Errorf("%d files were written", len(left))
			}
		})
	}
}

func TestRunChecksThatTheInfoBelongsToTheItem(t *testing.T) {
	path := t.TempDir() + "/abc.info.json"
	if err := os.WriteFile(path, []byte(`{"id":"abc","extractor":"youtube"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), "youtube-xyz", path, "/nowhere", t.TempDir(), false); !errors.Is(err, errOther) {
		t.Errorf("err = %v, want %v", err, errOther)
	}
}
