package iarchive

import (
	"errors"
	"reflect"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// The documents follow archive.org's Metadata API: most records of the archive
// have the source "original", like an uploaded file.
func TestExistingItemListsOnlyUploadedFilesAsOriginals(t *testing.T) {
	const id = "youtube-jNQXAC9IVRw"
	fake := newFakeIA(t)
	fake.setItem(id, `{"metadata":{"identifier":"youtube-jNQXAC9IVRw"},"files":[
		{"name":"__ia_thumb.jpg","source":"original","format":"Item Tile","size":"6892","md5":"01"},
		{"name":"jNQXAC9IVRw.info.json","source":"original","format":"JSON","size":"20824","md5":"02"},
		{"name":"jNQXAC9IVRw.webm","source":"original","format":"WebM","size":618670,"md5":"03"},
		{"name":"jNQXAC9IVRw.webp","source":"original","format":"WebP"},
		{"name":"jNQXAC9IVRw.en.vtt","source":"original","size":"9"},
		{"name":"jNQXAC9IVRw.jpg","format":"JPEG","md5":"05"},
		{"name":"jNQXAC9IVRw.ia.mp4","source":"derivative","format":"h.264 IA","original":"jNQXAC9IVRw.webm","size":"7","md5":"06"},
		{"name":"youtube-jNQXAC9IVRw.thumbs/a_000001.jpg","source":"derivative","format":"Thumbnail","size":"7","md5":"07"},
		{"name":"youtube-jNQXAC9IVRw_archive.torrent","source":"metadata","format":"Archive BitTorrent","size":"7"},
		{"name":"youtube-jNQXAC9IVRw_files.xml","source":"original","format":"Metadata","md5":"08"},
		{"name":"youtube-jNQXAC9IVRw_meta.sqlite","source":"original","format":"Metadata","size":"7","md5":"09"},
		{"name":"youtube-jNQXAC9IVRw_meta.xml","source":"original","format":"Metadata","size":"7","md5":"10"},
		{"name":"youtube-jNQXAC9IVRw_reviews.xml","source":"original","format":"Metadata","size":"7","md5":"11"},
		{"name":"youtube-jNQXAC9IVRw_rules.conf","source":"original","format":"Metadata","size":"7","md5":"12"},
		{"name":"other_meta.xml","source":"original","format":"Metadata","size":"7","md5":"13"}]}`)
	c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
	item, found, err := c.Find(t.Context(), meInfo)
	if err != nil || !found || len(item.Files) != 15 || !item.HasMedia {
		t.Fatalf("item = %+v found=%t err=%v", item, found, err)
	}
	want := []domain.ArchivedFile{
		{Name: "jNQXAC9IVRw.info.json", Size: 20824, MD5: "02"},
		{Name: "jNQXAC9IVRw.webm", Size: 618670, MD5: "03"},
		{Name: "jNQXAC9IVRw.webp"},
		{Name: "jNQXAC9IVRw.en.vtt", Size: 9},
		{Name: "jNQXAC9IVRw.jpg"}, // the size is missing, so it is not measured yet
		{Name: "other_meta.xml", Size: 7, MD5: "13"},
	}
	if !reflect.DeepEqual(item.Originals, want) {
		t.Errorf("originals = %+v\nwant %+v", item.Originals, want)
	}
}

// Items in test_collection are deleted after about 30 days, so it matters where
// an item is. The archive writes one collection as a text and several as a list.
func TestExistingItemNamesItsCollections(t *testing.T) {
	fake := newFakeIA(t)
	c, _ := newTestClient(t, fake)
	for id, tt := range map[string]struct {
		collection string
		want       []string
	}{
		"one":     {`"test_collection"`, []string{"test_collection"}},
		"several": {`["opensource_movies","community"]`, []string{"opensource_movies", "community"}},
		"none":    {`null`, nil},
		"strange": {`{"a":1}`, nil},
	} {
		fake.setItem(id, `{"metadata":{"collection":`+tt.collection+`},"files":[]}`)
		if item, found, err := c.Item(t.Context(), id); err != nil || !found || !reflect.DeepEqual(item.Collections, tt.want) {
			t.Errorf("%s: collections = %q, %t, %v; want %q", id, item.Collections, found, err, tt.want)
		}
	}
}

// The caller knows the item, so neither the video nor a search matters.
func TestItemLooksAtOneItem(t *testing.T) {
	fake := newFakeIA(t)
	c, _ := newTestClient(t, fake)
	if item, found, err := c.Item(t.Context(), "generic-video"); err != nil || found {
		t.Fatalf("absent item: %+v found=%t err=%v", item, found, err)
	}
	fake.setItem("generic-video", `{"metadata":{"originalurl":"https://b.example/video.mp4"},
		"files":[{"name":"video.mp4","source":"original","size":"3","md5":"03"}]}`)
	item, found, err := c.Item(t.Context(), "generic-video")
	if err != nil || !found || item.Identifier != "generic-video" || !item.HasMedia ||
		!reflect.DeepEqual(item.Originals, []domain.ArchivedFile{{Name: "video.mp4", Size: 3, MD5: "03"}}) {
		t.Fatalf("present item: %+v found=%t err=%v", item, found, err)
	}
	fake.setItem("broken", `{"error":"unavailable"}`)
	if _, found, err := c.Item(t.Context(), "broken"); err == nil || found {
		t.Fatalf("broken answer: found=%t err=%v", found, err)
	}
	if queries := fake.recordedQueries(); len(queries) != 0 {
		t.Errorf("searched for %v", queries)
	}
}

func TestFindOwnDoesNotSearch(t *testing.T) {
	fake := newFakeIA(t)
	fake.searchDocs = []map[string]any{{"identifier": "elsewhere", "originalurl": meInfo.WebpageURL}}
	c, _ := newTestClient(t, fake, WithIdentifier(tubeupID))
	if item, found, err := c.FindOwn(t.Context(), meInfo); err != nil || found {
		t.Fatalf("absent item: %+v found=%t err=%v", item, found, err)
	}
	fake.setItem("youtube-jNQXAC9IVRw", videoItem)
	if item, found, err := c.FindOwn(t.Context(), meInfo); err != nil || !found || item.Identifier != "youtube-jNQXAC9IVRw" {
		t.Fatalf("present item: %+v found=%t err=%v", item, found, err)
	}
	if queries := fake.recordedQueries(); len(queries) != 0 {
		t.Errorf("searched for %v", queries)
	}

	file := domain.Info{ID: "video", Extractor: "generic", WebpageURL: "https://a.example/video.mp4"}
	fake.setItem("generic-video", `{"metadata":{"originalurl":"https://b.example/video.mp4"},"files":[{"name":"video.mp4"}]}`)
	if _, found, err := c.FindOwn(t.Context(), file); found || !errors.Is(err, domain.ErrIdentifierTaken) {
		t.Fatalf("item of another video: found=%t err=%v", found, err)
	}
	nameless, _ := newTestClient(t, fake)
	if _, _, err := nameless.FindOwn(t.Context(), meInfo); !errors.Is(err, ErrNoIdentifier) {
		t.Fatalf("without an identifier function: %v", err)
	}
	unnamed, _ := newTestClient(t, fake, WithIdentifier(func(domain.Info) string { return "" }))
	if _, found, err := unnamed.FindOwn(t.Context(), meInfo); found || err != nil {
		t.Fatalf("video without an identifier: found=%t err=%v", found, err)
	}
}
