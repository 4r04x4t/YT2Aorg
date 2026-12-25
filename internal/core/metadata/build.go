package metadata

import (
	"regexp"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Collections tubeup chooses from the video's URL.
const (
	collectionAudio  = "opensource_audio"
	collectionMovies = "opensource_movies"
)

// defaultScanner is the scanner value when BuildOptions.Scanner is empty.
const defaultScanner = "YT2Aorg"

// fallbackCreator is tubeup's creator for videos without any uploader.
const fallbackCreator = "tubeup.py"

// maxSubjectBytes is the Internet Archive's limit for the subject field.
const maxSubjectBytes = 255

// licenseURLs is tubeup's determine_licenseurl table, copied exactly.
var licenseURLs = map[string]string{
	"Creative Commons Attribution license (reuse allowed)": "https://creativecommons.org/licenses/by/3.0/",
	"Attribution-NonCommercial-ShareAlike":                 "https://creativecommons.org/licenses/by-nc-sa/2.0/",
	"Attribution-NonCommercial":                            "https://creativecommons.org/licenses/by-nc/2.0/",
	"Attribution-NonCommercial-NoDerivs":                   "https://creativecommons.org/licenses/by-nc-nd/2.0/",
	"Attribution":                                          "https://creativecommons.org/licenses/by/2.0/",
	"Attribution-ShareAlike":                               "https://creativecommons.org/licenses/by-sa/2.0/",
	"Attribution-NoDerivs":                                 "https://creativecommons.org/licenses/by-nd/2.0/",
}

// newlineRE is tubeup's '\r?\n' description pattern.
var newlineRE = regexp.MustCompile("\r?\n")

// schemeRE matches a URL scheme the way Python's urlparse recognises one.
var schemeRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// BuildOptions controls Build.
type BuildOptions struct {
	// Collection is the target collection; "" chooses tubeup's default
	// (opensource_audio for soundcloud.com, else opensource_movies). It does
	// not change the mediatype, except that opensource_audio always means
	// audio: like in tubeup, the video's URL decides whether it is audio.
	Collection string
	// Custom holds user metadata (--meta key=value). Each key replaces the
	// field completely, after everything else; a key whose values are all
	// empty removes the field.
	Custom map[string][]string
	// Scanner identifies the uploading program, e.g. "YT2Aorg 0.1.0";
	// "" means "YT2Aorg".
	Scanner string
	// Today is the date used when the video has no valid upload_date, as
	// tubeup uses the current date. The zero value means time.Now().
	Today time.Time
}

// Build maps info to Internet Archive metadata exactly like tubeup's
// create_archive_org_metadata_from_youtubedl_meta, then applies opts.Custom
// (custom wins). Fields that tubeup would send empty or as None are left out.
//
// When info.Raw holds the original info.json object it is used, so that
// tubeup's handling of null and missing keys is reproduced exactly; otherwise
// the typed fields of info are used. Where tubeup would crash (a missing
// title or extractor_key, an unparsable upload_date) Build uses an empty
// value or today's date instead. The scanner field is YT2Aorg's own.
//
// The other deviation protects the uploader: credentials, client addresses,
// signatures, tokens and share IDs are left out of the published links, so a
// direct link to a signed media file does not expose its owner.
func Build(info domain.Info, opts BuildOptions) domain.Metadata {
	v, ok := decodeObject(info.Raw)
	if !ok {
		v = typedFields(info)
	}
	completeTwitch(v, info)
	for _, key := range []string{"webpage_url", "uploader_url", "channel_url"} {
		if s, ok := v[key].(string); ok {
			v[key] = publicLink(s)
		}
	}

	siteCollection := collectionFor(v["webpage_url"])
	collection := opts.Collection
	if collection == "" {
		collection = siteCollection
	}
	mediatype := "movies"
	if siteCollection == collectionAudio || collection == collectionAudio {
		mediatype = "audio"
	}
	date, year := uploadDate(v["upload_date"], opts.Today)

	m := domain.Metadata{}
	m.Set("mediatype", mediatype)
	m.Set("creator", creator(v))
	m.Set("collection", collection)
	m.Set("title", optStr(v, "title"))
	m.Set("description", description(v["description"]))
	m.Set("date", date)
	m.Set("year", year)
	m.Set("subject", subject(v))
	m.Set("originalurl", optStr(v, "webpage_url"))
	m.Set("licenseurl", licenseURL(v["license"]))
	m.Set("scanner", scanner(opts.Scanner))
	m.Set("channel", channel(v))

	for key, values := range opts.Custom {
		m.Set(key, values...)
	}
	return m
}

// typedFields builds the info.json view from info's typed fields. Empty
// fields are treated as missing keys.
func typedFields(info domain.Info) map[string]any {
	v := map[string]any{}
	for key, s := range map[string]string{
		"title":         info.Title,
		"webpage_url":   info.WebpageURL,
		"extractor_key": info.ExtractorKey,
		"uploader":      info.Uploader,
		"uploader_url":  info.UploaderURL,
		"creator":       info.Creator,
		"channel_url":   info.ChannelURL,
		"upload_date":   info.UploadDate,
		"license":       info.License,
	} {
		if s != "" {
			v[key] = s
		}
	}
	if info.Description != nil {
		v["description"] = *info.Description
	}
	if info.Categories != nil {
		v["categories"] = toAny(info.Categories)
	}
	if info.Tags != nil {
		v["tags"] = toAny(info.Tags)
	}
	return v
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// optStr returns '%s' % v[key], or "" when key is missing.
func optStr(v map[string]any, key string) string {
	x, ok := v[key]
	if !ok {
		return ""
	}
	return pyStr(x)
}

// collectionFor is tubeup's determine_collection_type: the audio collection
// when the URL's network location is exactly "soundcloud.com".
func collectionFor(webpageURL any) string {
	u, _ := webpageURL.(string)
	if netloc(u) == "soundcloud.com" {
		return collectionAudio
	}
	return collectionMovies
}

// netloc returns the network location part of a URL like Python's urlparse.
func netloc(u string) string {
	rest := u[len(schemeRE.FindString(u)):]
	if !strings.HasPrefix(rest, "//") {
		return ""
	}
	rest = rest[2:]
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

// creator picks TwitchClips' creator, else the uploader, else the uploader
// URL, else tubeup's program name.
func creator(v map[string]any) string {
	if v["extractor_key"] == "TwitchClips" && truthy(v["creator"]) {
		return pyStr(v["creator"])
	}
	for _, key := range []string{"uploader", "uploader_url"} {
		if truthy(v[key]) {
			return pyStr(v[key])
		}
	}
	return fallbackCreator
}

// uploadDate returns the date as YYYY-MM-DD and the year, from upload_date
// (YYYYMMDD) or, when it is missing or invalid, from today.
func uploadDate(raw any, today time.Time) (date, year string) {
	if s, ok := raw.(string); ok {
		if d, err := time.Parse("20060102", s); err == nil {
			date = d.Format(time.DateOnly)
			return date, date[:4]
		}
	}
	if today.IsZero() {
		today = time.Now()
	}
	date = today.Format(time.DateOnly)
	return date, date[:4]
}

// description replaces newlines with <br>; a missing or null description
// is empty.
func description(raw any) string {
	if raw == nil {
		return ""
	}
	return newlineRE.ReplaceAllString(pyStr(raw), "<br>")
}

// subject builds tubeup's "<extractor_key>;video;<categories>;<tags>;"
// string and trims it to 255 bytes with tubeup's loop: split on ";", drop
// the last element, join with ";", until it fits.
func subject(v map[string]any) string {
	var b strings.Builder
	b.WriteString(optStr(v, "extractor_key"))
	b.WriteString(";video;")
	for _, key := range []string{"categories", "tags"} {
		items, _ := pyIter(v[key])
		for _, item := range items {
			b.WriteString(pyStr(item))
			b.WriteByte(';')
		}
	}
	return trimSubject(b.String())
}

// trimSubject gives the result of tubeup's trimming loop in linear time.
// Dropping the last ";"-separated element until s fits cuts s at its last
// ";" at index ≤ 255; without one, the loop ends with "".
func trimSubject(s string) string {
	if len(s) <= maxSubjectBytes {
		return s
	}
	return s[:max(strings.LastIndexByte(s[:maxSubjectBytes+1], ';'), 0)]
}

// licenseURL maps a license name with tubeup's table; unknown → "".
func licenseURL(raw any) string {
	name, _ := raw.(string)
	return licenseURLs[name]
}

// channel is uploader_url when that key exists (even if null), else
// channel_url.
func channel(v map[string]any) string {
	for _, key := range []string{"uploader_url", "channel_url"} {
		if x, ok := v[key]; ok {
			if x == nil {
				return ""
			}
			return pyStr(x)
		}
	}
	return ""
}

func scanner(s string) string {
	if s == "" {
		return defaultScanner
	}
	return s
}
