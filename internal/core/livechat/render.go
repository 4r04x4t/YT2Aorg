package livechat

import (
	"archive/zip"
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"iter"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	defaultMaxAvatars     = 2_000
	defaultMaxAvatarFile  = 2 << 20
	defaultMaxAvatarTotal = 32 << 20
)

// Result lists generated side files and non-fatal warnings.
type Result struct {
	// Files begins with the page. Archives of its pictures follow.
	Files    []domain.File
	Warnings []error
	// Avatars and Emotes are how many pictures of authors and of emotes there are.
	Avatars, Emotes int
}

// Processor builds offline replay files from live-chat JSON, see Parse.
type Processor struct {
	// AvatarFetcher fetches the pictures of authors and of emotes. MaxAvatarFile is
	// the most bytes of a single one.
	AvatarFetcher  ports.ChatAvatarFetcher
	MaxAvatars     int
	MaxAvatarFile  int64
	MaxAvatarTotal int64
	MaxEmotes      int
	MaxEmoteTotal  int64
	// StreamStart, when known, is when the stream began. Chat captured from a
	// running stream is then timed from it; otherwise its times count from the
	// moment the chat was joined.
	StreamStart time.Time
	// Title is the title of the video, which the page shows. "" stands for the stem.
	Title string
}

// Process writes an escaped self-contained HTML replay and, when requested,
// a zip containing one bounded image per public avatar URL or emote. The files
// are named after stem, normally the video ID. The recording is read twice and
// never held in memory as a whole.
func (p Processor) Process(
	ctx context.Context,
	raw domain.File,
	stem string,
	mode domain.ChatMode,
) (Result, error) {
	if mode == domain.ChatOff {
		return Result{}, nil
	}
	chat := recording{path: raw.Path, streamStart: p.StreamStart}
	urls, emotes, warnings, err := chat.pictures()
	if err != nil {
		return Result{}, err
	}
	var avatars avatarSet
	if mode == domain.ChatMessagesAndAvatars {
		var failed []error
		avatars, failed = p.fetchAvatars(ctx, urls)
		warnings = append(warnings, failed...)
		avatars.emotes, failed = p.fetchEmotes(ctx, emotes)
		warnings = append(warnings, failed...)
	}
	stem = safeStem(stem)
	dir := filepath.Dir(raw.Path)
	htmlPath := filepath.Join(dir, stem+".live_chat.html")
	if err := writeHTML(htmlPath, pageHeading{Title: cmp.Or(p.Title, stem), Video: stem}, chat, avatars); err != nil {
		return Result{}, err
	}
	info, err := os.Stat(htmlPath)
	if err != nil {
		return Result{}, fmt.Errorf("stat live chat viewer: %w", err)
	}
	result := Result{
		Files:    []domain.File{{Name: filepath.Base(htmlPath), Path: htmlPath, Size: info.Size()}},
		Warnings: warnings,
		Avatars:  len(avatars.images),
		Emotes:   len(avatars.emotes.images),
	}
	if err := result.addZip(filepath.Join(dir, stem+".chat_avatars.zip"), avatars.images, avatarName); err != nil {
		return Result{}, err
	}
	if err := result.addZip(filepath.Join(dir, stem+".chat_emotes.zip"), avatars.emotes.images, emoteName); err != nil {
		return Result{}, err
	}
	return result, nil
}

// addZip writes the images, if there are any, to an archive at path.
func (r *Result) addZip(path string, images []avatarImage, name func(author, extension string) string) error {
	if len(images) == 0 {
		return nil
	}
	if err := writeZip(path, images, name); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat picture zip: %w", err)
	}
	r.Files = append(r.Files, domain.File{Name: filepath.Base(path), Path: path, Size: info.Size()})
	return nil
}

// avatarImage is one downloaded picture with its allowlisted MIME type. author is
// the ID when it is the picture of an emote.
type avatarImage struct {
	author string
	mime   string
	data   []byte
}

// avatarSet holds each author's picture once. index maps an author to the
// position of the picture, which also names its CSS class. emotes are the pictures
// inside the messages.
type avatarSet struct {
	images []avatarImage
	index  map[string]int
	emotes emoteSet
}

// authorKey identifies the author of a message.
func authorKey(message Message) string {
	if message.ChannelID != "" {
		return message.ChannelID
	}
	return message.Author
}

type viewMessage struct {
	Author, ChannelID, Text, Offset string
	Badges                          []string
	// Avatar is the CSS class of the author's picture, "" without one.
	Avatar string
	// Parts replaces Text when the message has a picture in it.
	Parts []viewPart
}

func (s avatarSet) view(message Message) viewMessage {
	view := viewMessage{
		Author: message.Author, ChannelID: message.ChannelID, Text: message.Text,
		Badges: message.Badges, Offset: formatOffset(message.Offset), Parts: s.emotes.parts(message),
	}
	if index, ok := s.index[authorKey(message)]; ok {
		view.Avatar = avatarClass(index)
	}
	return view
}

// avatarClass names a picture by number, so no text from the chat reaches a
// selector.
func avatarClass(index int) string { return fmt.Sprintf("a%d", index) }

// styles yields one CSS rule per picture. The page refers to a rule instead of
// repeating the picture in every message of its author.
func (s avatarSet) styles() iter.Seq[template.CSS] {
	return func(yield func(template.CSS) bool) {
		for index, image := range s.images {
			if !yield(image.style(avatarClass(index))) {
				return
			}
		}
		if len(s.emotes.images) > 0 && !yield(emoteStyle) {
			return
		}
		for index, image := range s.emotes.images {
			if !yield(image.style(s.emotes.class(index))) {
				return
			}
		}
	}
}

// style returns the CSS rule that shows the picture.
func (i avatarImage) style(class string) template.CSS {
	// html/template drops data URLs from untyped CSS. All variable parts are safe:
	// the class is a letter and a number, the type is allowlisted, and base64 has no
	// character with a meaning in CSS or HTML.
	return template.CSS("." + class + // #nosec G203 -- number, allowlisted MIME type and base64 only
		"{background-image:url(data:" + i.mime + ";base64," +
		base64.StdEncoding.EncodeToString(i.data) + ")}")
}

func (p Processor) fetchAvatars(ctx context.Context, urls map[string]string) (avatarSet, []error) {
	set := avatarSet{index: make(map[string]int)}
	if len(urls) == 0 {
		return set, nil
	}
	maxCount := p.MaxAvatars
	if maxCount <= 0 {
		maxCount = defaultMaxAvatars
	}
	maxFile, maxTotal := p.MaxAvatarFile, p.MaxAvatarTotal
	if maxFile <= 0 {
		maxFile = defaultMaxAvatarFile
	}
	if maxTotal <= 0 {
		maxTotal = defaultMaxAvatarTotal
	}
	if p.AvatarFetcher == nil {
		return set, []error{errors.New("chat avatar fetcher is not configured")}
	}
	var (
		total    int64
		warnings []error
	)
	for _, author := range sortedKeys(urls) {
		if len(set.images) >= maxCount {
			warnings = append(warnings, errors.New("chat avatar count limit reached"))
			break
		}
		image, err := p.fetchPicture(ctx, "avatar for "+author, urls[author], total, maxFile, maxTotal)
		if err != nil {
			warnings = append(warnings, err)
			continue
		}
		image.author = author
		set.index[author] = len(set.images)
		set.images = append(set.images, image)
		total += int64(len(image.data))
	}
	return set, warnings
}

// fetchPicture fetches one picture; what names it in errors.
func (p Processor) fetchPicture(
	ctx context.Context,
	what, url string,
	total, maxFile, maxTotal int64,
) (avatarImage, error) {
	data, contentType, err := p.AvatarFetcher.Fetch(ctx, url)
	if err != nil {
		return avatarImage{}, fmt.Errorf("fetch %s: %w", what, err)
	}
	if int64(len(data)) > maxFile || total+int64(len(data)) > maxTotal {
		return avatarImage{}, fmt.Errorf("%s exceeds configured limits", what)
	}
	mime := bareMIME(contentType)
	if _, ok := imageMIME(mime); !ok {
		return avatarImage{}, fmt.Errorf("%s is not a supported image", what)
	}
	return avatarImage{mime: mime, data: data}, nil
}

// pageHeading names the video that the chat belongs to.
type pageHeading struct{ Title, Video string }

// writeHTML streams the page to path and removes it again when it is not
// complete.
func writeHTML(path string, heading pageHeading, chat recording, avatars avatarSet) (err error) {
	page, err := template.New("chat").Parse(pageTemplate())
	if err != nil {
		return fmt.Errorf("parse live chat template: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- output path is built in the private recorder directory
	if err != nil {
		return fmt.Errorf("write live chat viewer: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	var readErr error
	output := bufio.NewWriter(f)
	renderErr := page.Execute(output, struct {
		pageHeading
		Styles   iter.Seq[template.CSS]
		Messages iter.Seq[viewMessage]
	}{pageHeading: heading, Styles: avatars.styles(), Messages: func(yield func(viewMessage) bool) {
		_, readErr = chat.each(func(message Message) bool { return yield(avatars.view(message)) })
	}})
	if err := errors.Join(renderErr, readErr, output.Flush(), f.Close()); err != nil {
		return fmt.Errorf("render live chat: %w", err)
	}
	return nil
}

func pageTemplate() string {
	return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'">
<title>{{.Title}} — live chat</title>
<style>
:root{color-scheme:light dark;font-family:system-ui,sans-serif}body{margin:0;background:Canvas;color:CanvasText}
header{position:sticky;top:0;background:Canvas;padding:1rem;border-bottom:1px solid color-mix(in srgb,CanvasText 20%,transparent)}
ol{list-style:none;margin:0;padding:0 1rem 3rem}li{display:grid;grid-template-columns:4.5rem 2rem 1fr;gap:.5rem;padding:.6rem 0;border-bottom:1px solid color-mix(in srgb,CanvasText 12%,transparent)}
time{font-variant-numeric:tabular-nums;color:GrayText}.avatar{width:2rem;height:2rem;border-radius:50%;background:center/cover}.text{white-space:pre-wrap;overflow-wrap:anywhere}.badges{color:GrayText;font-size:.8rem}
{{range .Styles}}{{.}}
{{end}}</style></head><body><header><h1>{{.Title}} — live chat</h1><p>Offline public replay. Video {{.Video}}. Times count from the start of the stream; a minus sign marks a message from before the start.</p></header><ol>
{{range .Messages}}<li><time>{{.Offset}}</time><span{{if .Avatar}} class="avatar {{.Avatar}}"{{end}}></span><div><strong>{{.Author}}</strong>{{if .ChannelID}} <small>@{{.ChannelID}}</small>{{end}}{{if .Badges}} <span class="badges">{{range .Badges}}[{{.}}] {{end}}</span>{{end}}<div class="text">{{range .Parts}}{{if .Emote}}<span class="emote {{.Emote}}" role="img" title="{{.Text}}" aria-label="{{.Text}}"></span>{{else}}{{.Text}}{{end}}{{else}}{{.Text}}{{end}}</div></div></li>
{{end}}</ol></body></html>`
}

// writeZip writes pictures to an archive. name gives each one its file name.
func writeZip(path string, images []avatarImage, name func(author, extension string) string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- output path is built in the private recorder directory
	if err != nil {
		return fmt.Errorf("create avatar zip: %w", err)
	}
	zw := zip.NewWriter(f)
	for _, image := range images {
		extension, ok := imageMIME(image.mime)
		if !ok {
			continue
		}
		header := &zip.FileHeader{
			Name:   name(image.author, extension),
			Method: zip.Deflate,
		}
		header.SetMode(0o600)
		writer, err := zw.CreateHeader(header)
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return fmt.Errorf("create avatar entry: %w", err)
		}
		if _, err := writer.Write(image.data); err != nil {
			_ = zw.Close()
			_ = f.Close()
			return fmt.Errorf("write avatar entry: %w", err)
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		return fmt.Errorf("close avatar zip: %w", err)
	}
	return f.Close()
}

func avatarName(author, extension string) string {
	sum := sha256.Sum256([]byte(author))
	return "avatar-" + hex.EncodeToString(sum[:8]) + "." + extension
}

// bareMIME strips parameters from a content type.
func bareMIME(contentType string) string {
	return strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
}

func imageMIME(contentType string) (extension string, ok bool) {
	switch bareMIME(contentType) {
	case "image/png":
		return "png", true
	case "image/jpeg":
		return "jpg", true
	case "image/webp":
		return "webp", true
	case "image/gif":
		return "gif", true
	default:
		return "", false
	}
}

// formatOffset prints a time as H:MM:SS, with a leading minus for a message
// sent before the stream began.
func formatOffset(offset time.Duration) string {
	sign := ""
	if offset <= -time.Second {
		sign, offset = "-", -offset
	}
	seconds := int64(offset / time.Second)
	return fmt.Sprintf("%s%d:%02d:%02d", sign, seconds/3600, seconds/60%60, seconds%60)
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func safeStem(value string) string {
	value = filepath.Base(value)
	var kept strings.Builder
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' ||
			r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			kept.WriteRune(r)
		}
	}
	if kept.Len() > 0 && kept.String() != "." && kept.String() != ".." {
		return kept.String()
	}
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:8])
}
