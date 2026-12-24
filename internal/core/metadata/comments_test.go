package metadata

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const rawComment = `{
	"id": "UgwX-1_a.9Zb", "parent": "root", "author_id": "UCabcdefghijklmnopqrstuv",
	"text": "my server is 203.0.113.9, see https://example.org/?token=abcdefghijklmnop1234 \u202eevil 😀",
	"html": "<b>203.0.113.9</b>", "author": "@198.51.100.7", "_time_text": "2 years ago (edited)",
	"author_url": "https://www.youtube.com/@someone?si=AbCdEfGhIjKlMnOp",
	"author_thumbnail": "https://yt3.ggpht.com/ytc/AIdro_kPictureName=s88-c-k-c0x00ffffff-no-rj",
	"like_count": 12, "is_pinned": false, "timestamp": 1700000000,
	"cookies": "SID=secret", "unknown": "client 203.0.113.9"
}`

func scrubbedComment(t *testing.T) map[string]any {
	t.Helper()
	var comment map[string]any
	if err := json.Unmarshal([]byte(rawComment), &comment); err != nil {
		t.Fatal(err)
	}
	return ScrubComment(comment)
}

func TestScrubCommentKeepsWhatPeopleWrote(t *testing.T) {
	var before map[string]any
	if err := json.Unmarshal([]byte(rawComment), &before); err != nil {
		t.Fatal(err)
	}
	after := scrubbedComment(t)
	for _, key := range []string{"id", "parent", "author_id", "text", "html", "author", "_time_text",
		"author_thumbnail", "like_count", "is_pinned", "timestamp"} {
		if !reflect.DeepEqual(before[key], after[key]) {
			t.Errorf("%s = %v, want %v", key, after[key], before[key])
		}
	}
	if got := after["author_url"]; got != "https://www.youtube.com/@someone" {
		t.Errorf("author_url = %v", got)
	}
	if _, ok := after["cookies"]; ok {
		t.Error("cookies are still there")
	}
	if got := after["unknown"]; got != "client 0.0.0.0" {
		t.Errorf("unknown = %v", got)
	}
}

func TestScrubTreatsInlineCommentsTheSame(t *testing.T) {
	clean, err := Scrub([]byte(`{"id":"a","description":"203.0.113.9","comments":[` + rawComment + `, "203.0.113.9", null]}`))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Description string `json:"description"`
		Comments    []any  `json:"comments"`
	}
	if err := json.Unmarshal(clean, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Description != "0.0.0.0" {
		t.Errorf("description = %q", doc.Description)
	}
	if !reflect.DeepEqual(doc.Comments[0], any(scrubbedComment(t))) {
		t.Errorf("inline comment = %v", doc.Comments[0])
	}
	if doc.Comments[1] != "0.0.0.0" || doc.Comments[2] != nil {
		t.Errorf("other elements = %v", doc.Comments[1:])
	}
	if strings.Contains(string(clean), "SID=secret") {
		t.Error("a cookie survived")
	}
}
