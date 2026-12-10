package livechat

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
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

// Result lists generated side files and non-fatal avatar download warnings.
type Result struct {
	Files    []domain.File
	Warnings []error
}

// Processor builds offline replay files from yt-dlp live-chat JSON.
type Processor struct {
	AvatarFetcher  ports.ChatAvatarFetcher
	MaxAvatars     int
	MaxAvatarFile  int64
	MaxAvatarTotal int64
}

// Process writes an escaped self-contained HTML replay and, when requested,
// a zip containing one bounded image per public avatar URL.
func (p Processor) Process(
	ctx context.Context,
	raw domain.File,
	identifier string,
	mode domain.ChatMode,
) (Result, error) {
	if mode == domain.ChatOff {
		return Result{}, nil
	}
	f, err := os.Open(raw.Path) // #nosec G304 -- recorder-owned private file
	if err != nil {
		return Result{}, fmt.Errorf("open live chat: %w", err)
	}
	defer func() { _ = f.Close() }()
	messages, err := parseReader(f)
	if err != nil {
		return Result{}, err
	}
	view := makeView(messages)
	var warnings []error
	avatars := map[string][]byte(nil)
	types := map[string]string(nil)
	if mode == domain.ChatMessagesAndAvatars {
		avatars, types, warnings = p.fetchAvatars(ctx, messages)
		applyAvatars(view, avatars, types)
	}
	stem := safeStem(identifier)
	dir := filepath.Dir(raw.Path)
	htmlPath := filepath.Join(dir, stem+".live_chat.html")
	if err := writeHTML(htmlPath, stem, view); err != nil {
		return Result{}, err
	}
	info, err := os.Stat(htmlPath)
	if err != nil {
		return Result{}, fmt.Errorf("stat live chat viewer: %w", err)
	}
	result := Result{
		Files:    []domain.File{{Name: filepath.Base(htmlPath), Path: htmlPath, Size: info.Size()}},
		Warnings: warnings,
	}
	if len(avatars) == 0 {
		return result, nil
	}
	zipPath := filepath.Join(dir, stem+".chat_avatars.zip")
	if err := writeAvatarZip(zipPath, avatars, types); err != nil {
		return Result{}, err
	}
	info, err = os.Stat(zipPath)
	if err != nil {
		return Result{}, fmt.Errorf("stat avatar zip: %w", err)
	}
	result.Files = append(result.Files, domain.File{
		Name: filepath.Base(zipPath), Path: zipPath, Size: info.Size(),
	})
	return result, nil
}

type viewMessage struct {
	Author, ChannelID, Text, Offset string
	Badges                          []string
	Avatar                          template.URL
	avatarKey                       string
}

func makeView(messages []Message) []viewMessage {
	view := make([]viewMessage, len(messages))
	for i, message := range messages {
		view[i] = viewMessage{
			Author: message.Author, ChannelID: message.ChannelID, Text: message.Text,
			Badges: append([]string(nil), message.Badges...), Offset: formatOffset(message.Offset),
			avatarKey: message.ChannelID,
		}
		if view[i].avatarKey == "" {
			view[i].avatarKey = message.Author
		}
	}
	return view
}

func applyAvatars(messages []viewMessage, avatars map[string][]byte, types map[string]string) {
	for index := range messages {
		key := messages[index].avatarKey
		data, ok := avatars[key]
		if !ok {
			continue
		}
		// The MIME type is allowlisted before this data URL is constructed.
		messages[index].Avatar = template.URL( // #nosec G203 -- only bounded, allowlisted images are embedded
			"data:" + types[key] + ";base64," + base64.StdEncoding.EncodeToString(data))
	}
}

func (p Processor) fetchAvatars(
	ctx context.Context,
	messages []Message,
) (map[string][]byte, map[string]string, []error) {
	avatars := make(map[string][]byte)
	types := make(map[string]string)
	byAuthor := make(map[string]string)
	for _, message := range messages {
		key := message.ChannelID
		if key == "" {
			key = message.Author
		}
		if byAuthor[key] == "" && message.AvatarURL != "" {
			byAuthor[key] = message.AvatarURL
		}
	}
	if len(byAuthor) == 0 {
		return avatars, types, nil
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
		return avatars, types, []error{errors.New("chat avatar fetcher is not configured")}
	}
	authors := sortedKeys(byAuthor)
	var (
		total    int64
		warnings []error
	)
	for _, author := range authors {
		if len(avatars) >= maxCount {
			warnings = append(warnings, errors.New("chat avatar count limit reached"))
			break
		}
		data, contentType, err := p.fetchAvatar(ctx, author, byAuthor[author], total, maxFile, maxTotal)
		if err != nil {
			warnings = append(warnings, err)
			continue
		}
		avatars[author] = data
		types[author] = contentType
		total += int64(len(data))
	}
	return avatars, types, warnings
}

func (p Processor) fetchAvatar(
	ctx context.Context,
	author, url string,
	total, maxFile, maxTotal int64,
) ([]byte, string, error) {
	data, contentType, err := p.AvatarFetcher.Fetch(ctx, url)
	if err != nil {
		return nil, "", fmt.Errorf("fetch avatar for %s: %w", author, err)
	}
	if int64(len(data)) > maxFile || total+int64(len(data)) > maxTotal {
		return nil, "", fmt.Errorf("avatar for %s exceeds configured limits", author)
	}
	if _, ok := imageMIME(contentType); !ok {
		return nil, "", fmt.Errorf("avatar for %s is not a supported image", author)
	}
	return data, contentType, nil
}

func writeHTML(path, title string, messages []viewMessage) error {
	page, err := template.New("chat").Parse(pageTemplate())
	if err != nil {
		return fmt.Errorf("parse live chat template: %w", err)
	}
	var output bytes.Buffer
	if err := page.Execute(&output, struct {
		Title    string
		Messages []viewMessage
	}{Title: title, Messages: messages}); err != nil {
		return fmt.Errorf("render live chat: %w", err)
	}
	if err := os.WriteFile(path, output.Bytes(), 0o600); err != nil {
		return fmt.Errorf("write live chat viewer: %w", err)
	}
	return nil
}

func pageTemplate() string {
	return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>{{.Title}} — live chat</title>
<style>
:root{color-scheme:light dark;font-family:system-ui,sans-serif}body{margin:0;background:Canvas;color:CanvasText}
header{position:sticky;top:0;background:Canvas;padding:1rem;border-bottom:1px solid color-mix(in srgb,CanvasText 20%,transparent)}
ol{list-style:none;margin:0;padding:0 1rem 3rem}li{display:grid;grid-template-columns:4.5rem 2rem 1fr;gap:.5rem;padding:.6rem 0;border-bottom:1px solid color-mix(in srgb,CanvasText 12%,transparent)}
time{font-variant-numeric:tabular-nums;color:GrayText}img{width:2rem;height:2rem;border-radius:50%;object-fit:cover}.text{white-space:pre-wrap;overflow-wrap:anywhere}.badges{color:GrayText;font-size:.8rem}
</style></head><body><header><h1>{{.Title}} — live chat</h1><p>Offline public replay.</p></header><ol>
{{range .Messages}}<li><time>{{.Offset}}</time><span>{{if .Avatar}}<img src="{{.Avatar}}" alt="">{{end}}</span><div><strong>{{.Author}}</strong>{{if .ChannelID}} <small>@{{.ChannelID}}</small>{{end}}{{if .Badges}} <span class="badges">{{range .Badges}}[{{.}}] {{end}}</span>{{end}}<div class="text">{{.Text}}</div></div></li>{{end}}
</ol></body></html>`
}

func writeAvatarZip(path string, avatars map[string][]byte, types map[string]string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- output path is built in the private recorder directory
	if err != nil {
		return fmt.Errorf("create avatar zip: %w", err)
	}
	zw := zip.NewWriter(f)
	for _, author := range sortedKeys(avatars) {
		extension, ok := imageMIME(types[author])
		if !ok {
			continue
		}
		name := avatarName(author, extension)
		header := &zip.FileHeader{
			Name:   name,
			Method: zip.Deflate,
		}
		header.SetMode(0o600)
		writer, err := zw.CreateHeader(header)
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return fmt.Errorf("create avatar entry: %w", err)
		}
		if _, err := writer.Write(avatars[author]); err != nil {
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

func imageMIME(contentType string) (extension string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0])) {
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

func formatOffset(offset time.Duration) string {
	hours := offset / time.Hour
	offset -= hours * time.Hour
	minutes := offset / time.Minute
	offset -= minutes * time.Minute
	seconds := offset / time.Second
	return fmt.Sprintf("%d:%02d:%02d", hours, minutes, seconds)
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
