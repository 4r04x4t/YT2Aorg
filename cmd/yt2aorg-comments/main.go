// Command yt2aorg-comments adds the comments of a video to one of the owner's
// own items that was archived without them. It adds two new files and never
// replaces one. It is not part of the product.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/ytdlp"
	"github.com/4r04x4t/YT2Aorg/internal/core/comments"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// fetchTime is the longest time for the comments of one video.
const fetchTime = 30 * time.Minute

var (
	errNoComments = errors.New("the page has no comment section, or nobody has written a comment")
	errOther      = errors.New("the comments belong to another video")
)

// video is what the tool needs from the info.json of the item.
type video struct {
	ID           string `json:"id"`
	Extractor    string `json:"extractor"`
	Title        string `json:"title"`
	WebpageURL   string `json:"webpage_url"`
	CommentCount int    `json:"comment_count"`
}

func main() {
	item := flag.String("item", "", "identifier of the item")
	info := flag.String("info", "", "the info.json of the item, named as in the item")
	tools := flag.String("tools", "", "directory with yt-dlp and deno")
	dir := flag.String("dir", "", "directory for the files; it must be new or empty")
	upload := flag.Bool("upload", false, "add the files to the item")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *item, *info, *tools, *dir, *upload); err != nil {
		fmt.Fprintln(os.Stderr, "failed:", err)
		os.Exit(1) //nolint:gocritic // nothing is left to clean up
	}
}

func run(ctx context.Context, item, infoPath, tools, dir string, upload bool) error {
	stem, ok := strings.CutSuffix(filepath.Base(infoPath), ".info.json")
	if !ok || item == "" || tools == "" || dir == "" {
		return errors.New("-item, -info <name>.info.json, -tools and -dir are needed")
	}
	raw, err := os.ReadFile(infoPath) // #nosec G304 -- named by the owner on the command line
	if err != nil {
		return err
	}
	var v video
	if err := json.Unmarshal(raw, &v); err != nil {
		return fmt.Errorf("read %s: %w", infoPath, err)
	}
	if v.ID == "" || !strings.HasSuffix(item, "-"+v.ID) {
		return fmt.Errorf("%w: item %s, info.json of %q", errOther, item, v.ID)
	}
	limits := domain.CommentOptions{Mode: domain.CommentsAll}.WithDefaults()
	runner := ytdlp.New(ytdlp.Options{
		Binary: filepath.Join(tools, "yt-dlp"), ExtraArgs: []string{"--sleep-requests", "3"},
		Env: []string{"PATH=" + tools + string(os.PathListSeparator) + os.Getenv("PATH")}, TempDir: dir,
	})
	fetched, fetchErr := runner.Comments(ctx, ports.CommentsRequest{
		URL: v.WebpageURL, Dir: filepath.Join(dir, "fetch"), Comments: limits, Timeout: fetchTime,
	})
	if fetchErr != nil {
		// An item can take a file only once, so half a list is not good enough.
		return fmt.Errorf("fetch comments: %w", fetchErr)
	}
	document, err := os.ReadFile(fetched) // #nosec G304 -- file in our own directory
	if err != nil {
		return err
	}
	files, report, err := write(dir, stem, v, document, limits, time.Now())
	if err != nil {
		return err
	}
	fmt.Printf("%s: %d comments, the page announced %d when it was archived\n", item, report.Count, v.CommentCount)
	if !upload {
		return nil
	}
	return add(ctx, domain.Item{Identifier: item, Files: files}, v)
}

// write makes the two files from yt-dlp's document: the readable page that other
// items have too, and the same comments as data. The item's info.json, where
// they would normally be, stays as it is.
func write(dir, stem string, v video, document []byte, limits domain.CommentOptions, now time.Time) ([]domain.File, domain.CommentsReport, error) {
	var lines bytes.Buffer
	sum, err := comments.Clean(&lines, bytes.NewReader(document), limits)
	report := domain.CommentsReport{Count: sum.Count, Total: v.CommentCount, Cut: sum.Cut}
	switch {
	case err != nil:
		return nil, report, fmt.Errorf("read comments: %w", err)
	case sum.ID != v.ID || sum.Extractor != v.Extractor:
		return nil, report, fmt.Errorf("%w: %s %s", errOther, sum.Extractor, sum.ID)
	case sum.Count == 0:
		return nil, report, fmt.Errorf("%w (section offered: %t)", errNoComments, sum.Offered)
	case !sum.Finished:
		return nil, report, fmt.Errorf("%w: the list of comments ended early", domain.ErrIncompleteDownload)
	}
	data, err := json.Marshal(map[string]string{"id": v.ID, "extractor": v.Extractor, "webpage_url": v.WebpageURL})
	if err != nil {
		return nil, report, err
	}
	page := comments.Page{Title: v.Title, Source: v.WebpageURL, Mode: limits.Mode, Report: report, FetchedAt: now}
	var files []domain.File
	for _, file := range []struct {
		suffix string
		write  func(io.Writer) error
	}{
		{".comments.json", func(w io.Writer) error { return comments.Merge(w, data, bytes.NewReader(lines.Bytes()), report) }},
		{".comments.html", func(w io.Writer) error { return page.Write(w, bytes.NewReader(lines.Bytes())) }},
	} {
		var content bytes.Buffer
		if err := file.write(&content); err != nil {
			return nil, report, err
		}
		path := filepath.Join(dir, stem+file.suffix)
		if err := os.WriteFile(path, content.Bytes(), 0o600); err != nil {
			return nil, report, err
		}
		files = append(files, domain.File{Name: stem + file.suffix, Path: path, Size: int64(content.Len())})
	}
	return files, report, nil
}

// add sends the files to the item, which must exist and hold a video, and waits
// until archive.org lists them.
func add(ctx context.Context, item domain.Item, v video) error {
	creds, err := iarchive.LoadCredentials(os.Getenv, iarchive.DefaultConfigPaths(os.Getenv, os.Getenv("HOME")))
	if err != nil {
		return err
	}
	client, err := iarchive.New(creds, iarchive.WithIdentifier(func(domain.Info) string { return item.Identifier }),
		iarchive.WithBusyNotice(func(n iarchive.BusyNotice) {
			fmt.Println("archive.org is overloaded, waiting", n.Wait.Round(time.Second), n.Reason)
		}))
	if err != nil {
		return err
	}
	existing, found, err := client.Find(ctx, domain.Info{ID: v.ID, Extractor: v.Extractor, WebpageURL: v.WebpageURL})
	if err != nil {
		return err
	}
	if !found || existing.Identifier != item.Identifier || !existing.HasMedia {
		return fmt.Errorf("%w: %s", domain.ErrIncompleteItem, item.Identifier)
	}
	if err := client.Append(ctx, item); err != nil {
		return err
	}
	if err := client.Verify(ctx, item); err != nil {
		return err
	}
	fmt.Println("added:", item.Files[0].Name, item.Files[1].Name)
	return nil
}
