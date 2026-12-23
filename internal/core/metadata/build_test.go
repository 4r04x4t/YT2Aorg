package metadata

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

var today = time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)

func rawInfo(raw string) domain.Info {
	return domain.Info{Raw: []byte(raw)}
}

func TestBuildFields(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		key  string
		want []string
	}{
		{"title string", `{"title":"T"}`, "title", []string{"T"}},
		{"title number like Python str", `{"title":42}`, "title", []string{"42"}},
		{"title float like Python repr", `{"title":1.50}`, "title", []string{"1.5"}},
		{"title integral float keeps .0", `{"title":2.0}`, "title", []string{"2.0"}},
		{"title large float uses exponent", `{"title":1e20}`, "title", []string{"1e+20"}},
		{"title small float uses exponent", `{"title":0.00001}`, "title", []string{"1e-05"}},
		{"title bool", `{"title":true}`, "title", []string{"True"}},
		{"title null like Python", `{"title":null}`, "title", []string{"None"}},
		{"title missing", `{}`, "title", nil},
		{"title list like Python str", `{"title":["a"]}`, "title", []string{`['a']`}},
		{"title mixed list like Python str", `{"title":[1,null,true,1.50,"a\nb",[],{}]}`, "title", []string{`[1, None, True, 1.5, 'a\nb', [], {}]`}},
		{"title object like Python str", `{"title":{"k":"v","n":[2]}}`, "title", []string{`{'k': 'v', 'n': [2]}`}},
		{"subject nested list tag", `{"extractor_key":"X","tags":[["a"]]}`, "subject", []string{"X;video;['a'];"}},
		{"description CRLF and LF", `{"description":"a\r\nb\nc\rd"}`, "description", []string{"a<br>b<br>c\rd"}},
		{"description null", `{"description":null}`, "description", nil},
		{"description number", `{"description":7}`, "description", []string{"7"}},
		{"date", `{"upload_date":"20150105"}`, "date", []string{"2015-01-05"}},
		{"year", `{"upload_date":"20150105"}`, "year", []string{"2015"}},
		{"date missing uses today", `{}`, "date", []string{"2026-03-04"}},
		{"date invalid uses today", `{"upload_date":"2015-01-05"}`, "date", []string{"2026-03-04"}},
		{"date number uses today", `{"upload_date":20150105}`, "date", []string{"2026-03-04"}},
		{"year from today", `{}`, "year", []string{"2026"}},
		{"creator uploader", `{"uploader":"U","uploader_url":"L"}`, "creator", []string{"U"}},
		{"creator uploader_url", `{"uploader":"","uploader_url":"L"}`, "creator", []string{"L"}},
		{"creator zero uploader is falsy", `{"uploader":0,"uploader_url":"L"}`, "creator", []string{"L"}},
		{"creator number uploader", `{"uploader":3}`, "creator", []string{"3"}},
		{"creator fallback", `{"uploader":null}`, "creator", []string{"tubeup.py"}},
		{"creator empty list is falsy", `{"uploader":[]}`, "creator", []string{"tubeup.py"}},
		{"creator empty object is falsy", `{"uploader":{}}`, "creator", []string{"tubeup.py"}},
		{"creator false is falsy", `{"uploader":false}`, "creator", []string{"tubeup.py"}},
		{"creator TwitchClips uses creator", `{"extractor_key":"TwitchClips","creator":"C","uploader":"U"}`, "creator", []string{"C"}},
		{"creator TwitchClips without creator", `{"extractor_key":"TwitchClips","creator":"","uploader":"U"}`, "creator", []string{"U"}},
		{"creator ignored for other extractors", `{"extractor_key":"Youtube","creator":"C","uploader":"U"}`, "creator", []string{"U"}},
		{"subject basic", `{"extractor_key":"Youtube","categories":["A"],"tags":["b","c"]}`, "subject", []string{"Youtube;video;A;b;c;"}},
		{"subject missing extractor_key", `{}`, "subject", []string{";video;"}},
		{"subject string tags iterate characters", `{"extractor_key":"X","tags":"ab"}`, "subject", []string{"X;video;a;b;"}},
		{"subject null tags ignored", `{"extractor_key":"X","tags":null,"categories":null}`, "subject", []string{"X;video;"}},
		{"subject number tags ignored", `{"extractor_key":"X","tags":5}`, "subject", []string{"X;video;"}},
		{"subject non-string tag elements", `{"extractor_key":"X","tags":[1,null,true]}`, "subject", []string{"X;video;1;None;True;"}},
		{"originalurl", `{"webpage_url":"https://w/x"}`, "originalurl", []string{"https://w/x"}},
		{"licenseurl known", `{"license":"Attribution-NoDerivs"}`, "licenseurl", []string{"https://creativecommons.org/licenses/by-nd/2.0/"}},
		{"licenseurl unknown omitted", `{"license":"Standard YouTube License"}`, "licenseurl", nil},
		{"licenseurl non-string omitted", `{"license":1}`, "licenseurl", nil},
		{"channel uploader_url", `{"uploader_url":"U","channel_url":"C"}`, "channel", []string{"U"}},
		{"channel null uploader_url hides channel_url", `{"uploader_url":null,"channel_url":"C"}`, "channel", nil},
		{"channel channel_url", `{"channel_url":"C"}`, "channel", []string{"C"}},
		{"channel absent", `{}`, "channel", nil},
		{"collection default", `{"webpage_url":"https://www.youtube.com/watch?v=x"}`, "collection", []string{"opensource_movies"}},
		{"collection soundcloud", `{"webpage_url":"https://soundcloud.com/a/b"}`, "collection", []string{"opensource_audio"}},
		{"mediatype audio", `{"webpage_url":"https://soundcloud.com/a/b"}`, "mediatype", []string{"audio"}},
		{"mediatype movies", `{"webpage_url":"https://www.youtube.com/"}`, "mediatype", []string{"movies"}},
		{"collection www.soundcloud is movies", `{"webpage_url":"https://www.soundcloud.com/a"}`, "collection", []string{"opensource_movies"}},
		{"collection soundcloud with port is movies", `{"webpage_url":"https://soundcloud.com:443/a"}`, "collection", []string{"opensource_movies"}},
		{"collection soundcloud no path", `{"webpage_url":"https://soundcloud.com"}`, "collection", []string{"opensource_audio"}},
		{"collection no scheme is movies", `{"webpage_url":"soundcloud.com/a"}`, "collection", []string{"opensource_movies"}},
		{"collection non-string url", `{"webpage_url":5}`, "collection", []string{"opensource_movies"}},
		{"scanner default", `{}`, "scanner", []string{"YT2Aorg"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Build(rawInfo(tt.raw), BuildOptions{Today: today})
			if !reflect.DeepEqual(got[tt.key], tt.want) {
				t.Errorf("%s = %#v, want %#v", tt.key, got[tt.key], tt.want)
			}
		})
	}
}

// tubeupTrim is tubeup's loop: while the subject is over 255 bytes, split it
// on ";", drop the last element and join it again.
func tubeupTrim(s string) string {
	for len(s) > maxSubjectBytes {
		parts := strings.Split(s, ";")
		s = strings.Join(parts[:len(parts)-1], ";")
	}
	return s
}

func TestTrimSubjectMatchesTubeupLoop(t *testing.T) {
	inputs := []string{
		"",
		"short;",
		strings.Repeat("x", 300),
		strings.Repeat("x", 255),
		strings.Repeat("x", 255) + ";",
		strings.Repeat("x", 256) + ";",
		strings.Repeat("x", 254) + ";y",
		strings.Repeat("ab;", 200),
		";" + strings.Repeat("é", 200) + ";z;",
		strings.Repeat(";", 300),
	}
	for n := 1; n < 40; n++ {
		inputs = append(inputs, strings.Repeat(strings.Repeat("t", n)+";", 600/n))
	}
	for _, in := range inputs {
		if got, want := trimSubject(in), tubeupTrim(in); got != want {
			t.Errorf("trimSubject(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildSubjectManyTags(t *testing.T) {
	tags := `"tagabcdefg"` + strings.Repeat(`,"tagabcdefg"`, 49_999)
	begin := time.Now()
	got := Build(rawInfo(`{"extractor_key":"X","title":"x","tags":[`+tags+`]}`), BuildOptions{Today: today}).Get("subject")
	if d := time.Since(begin); d > 5*time.Second {
		t.Fatalf("Build took %v for 50000 tags", d)
	}
	if want := tubeupTrim("X;video;" + strings.Repeat("tagabcdefg;", 30)); got != want {
		t.Errorf("subject = %q, want %q", got, want)
	}
}

func TestBuildSubjectTrimming(t *testing.T) {
	tags := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		tags = append(tags, `"tag `+strings.Repeat("é", 3)+`"`)
	}
	raw := `{"extractor_key":"Youtube","tags":[` + strings.Join(tags, ",") + `]}`
	got := Build(rawInfo(raw), BuildOptions{Today: today}).Get("subject")
	if len(got) > 255 {
		t.Fatalf("subject is %d bytes", len(got))
	}
	if strings.HasSuffix(got, ";") {
		t.Errorf("trimmed subject keeps tubeup's quirk of no trailing ';': %q", got)
	}
	if !strings.HasPrefix(got, "Youtube;video;tag ééé;") {
		t.Errorf("subject = %q", got)
	}

	short := Build(rawInfo(`{"extractor_key":"Youtube","tags":["a"]}`), BuildOptions{Today: today}).Get("subject")
	if short != "Youtube;video;a;" {
		t.Errorf("short subject = %q", short)
	}
}

func TestBuildWithoutRaw(t *testing.T) {
	desc := "line1\nline2"
	info := domain.Info{
		ID:           "abc",
		Extractor:    "youtube",
		ExtractorKey: "Youtube",
		Title:        "Title",
		WebpageURL:   "https://www.youtube.com/watch?v=abc",
		Uploader:     "Up",
		UploaderURL:  "https://www.youtube.com/@up",
		ChannelURL:   "https://www.youtube.com/channel/UCx",
		UploadDate:   "20200102",
		Description:  &desc,
		Categories:   []string{"Music"},
		Tags:         []string{"t1"},
		License:      "Attribution",
	}
	want := domain.Metadata{
		"mediatype":   {"movies"},
		"collection":  {"opensource_movies"},
		"creator":     {"Up"},
		"title":       {"Title"},
		"description": {"line1<br>line2"},
		"date":        {"2020-01-02"},
		"year":        {"2020"},
		"subject":     {"Youtube;video;Music;t1;"},
		"originalurl": {"https://www.youtube.com/watch?v=abc"},
		"licenseurl":  {"https://creativecommons.org/licenses/by/2.0/"},
		"channel":     {"https://www.youtube.com/@up"},
		"scanner":     {"YT2Aorg 1.0"},
	}
	got := Build(info, BuildOptions{Today: today, Scanner: "YT2Aorg 1.0"})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Build() =\n%v\nwant\n%v", got, want)
	}

	// Raw that is not a JSON object is ignored as well.
	info.Raw = []byte(`[1,2]`)
	info.UploaderURL = ""
	got = Build(info, BuildOptions{Today: today})
	if got.Get("channel") != "https://www.youtube.com/channel/UCx" {
		t.Errorf("channel = %q", got.Get("channel"))
	}
}

func TestBuildOptions(t *testing.T) {
	info := rawInfo(`{"title":"T","webpage_url":"https://www.youtube.com/watch?v=x"}`)

	got := Build(info, BuildOptions{Today: today, Collection: "opensource_audio"})
	if got.Get("collection") != "opensource_audio" || got.Get("mediatype") != "audio" {
		t.Errorf("collection option: %v", got)
	}

	got = Build(info, BuildOptions{Today: today, Collection: "my_collection"})
	if got.Get("collection") != "my_collection" || got.Get("mediatype") != "movies" {
		t.Errorf("custom collection: %v", got)
	}

	got = Build(info, BuildOptions{
		Today: today,
		Custom: map[string][]string{
			"collection": {"a", "b"},
			"title":      {"Override"},
			"subject":    {""},
			"language":   {"hun"},
		},
	})
	if !reflect.DeepEqual(got["collection"], []string{"a", "b"}) {
		t.Errorf("collection = %v", got["collection"])
	}
	if got.Get("title") != "Override" || got.Get("language") != "hun" {
		t.Errorf("custom = %v", got)
	}
	if _, ok := got["subject"]; ok {
		t.Error("an empty custom value removes the field")
	}
	if got.Get("mediatype") != "movies" {
		t.Error("custom collection does not change mediatype, like tubeup")
	}
}

// Like in tubeup the video's URL decides whether it is audio; another
// collection does not turn a SoundCloud track into a movie (D7).
func TestBuildMediatypeOfAudioSites(t *testing.T) {
	const track = "https://soundcloud.com/artist/track"
	tests := []struct {
		name, url, collection string
		custom                map[string][]string
		want                  string
	}{
		{"default", track, "", nil, "audio"},
		{"own collection", track, "my_podcasts", nil, "audio"},
		{"own collection as metadata", track, "", map[string][]string{"collection": {"my_podcasts"}}, "audio"},
		{"movie collection", track, "opensource_movies", nil, "audio"},
		{"audio collection on a video site", "https://vimeo.com/1", "opensource_audio", nil, "audio"},
		{"own collection on a video site", "https://vimeo.com/1", "my_podcasts", nil, "movies"},
		{"mediatype chosen by the user", track, "my_films", map[string][]string{"mediatype": {"movies"}}, "movies"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Build(rawInfo(`{"webpage_url":"`+tt.url+`"}`),
				BuildOptions{Today: today, Collection: tt.collection, Custom: tt.custom})
			if got.Get("mediatype") != tt.want {
				t.Errorf("mediatype = %q, want %q", got.Get("mediatype"), tt.want)
			}
			if tt.collection != "" && got.Get("collection") != tt.collection {
				t.Errorf("collection = %q, want %q", got.Get("collection"), tt.collection)
			}
		})
	}
}

// The links of an item are public, so they must not carry what identifies the
// uploader, for the raw document and for the typed fields alike.
func TestBuildCleansLinks(t *testing.T) {
	const signed = "https://cdn.example/clip.mp4?expire=1765000000&ip=203.0.113.9&quality=hd&sig=SECRETSIG"
	infos := map[string]domain.Info{
		"raw":   rawInfo(`{"webpage_url":"` + signed + `","uploader_url":"https://site.example/u/7?token=SECRET","title":"1.1.1.1 is fast"}`),
		"typed": {WebpageURL: signed, UploaderURL: "https://site.example/u/7?token=SECRET", Title: "1.1.1.1 is fast"},
	}
	for name, info := range infos {
		t.Run(name, func(t *testing.T) {
			got := Build(info, BuildOptions{Today: today})
			want := map[string]string{
				"originalurl": "https://cdn.example/clip.mp4?quality=hd",
				"channel":     "https://site.example/u/7",
				"creator":     "https://site.example/u/7",
				"title":       "1.1.1.1 is fast",
			}
			for key, value := range want {
				if got.Get(key) != value {
					t.Errorf("%s = %q, want %q", key, got.Get(key), value)
				}
			}
		})
	}
}

func TestBuildTodayDefaultsToNow(t *testing.T) {
	got := Build(rawInfo(`{}`), BuildOptions{}).Get("date")
	if _, err := time.Parse("2006-01-02", got); err != nil {
		t.Errorf("date = %q: %v", got, err)
	}
}

func TestBuildDoesNotShareCustomSlices(t *testing.T) {
	custom := map[string][]string{"collection": {"a"}}
	got := Build(rawInfo(`{}`), BuildOptions{Today: today, Custom: custom})
	got["collection"][0] = "changed"
	if custom["collection"][0] != "a" {
		t.Error("Build must not alias the caller's Custom slices")
	}
}
