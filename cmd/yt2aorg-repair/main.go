// Command yt2aorg-repair replaces a fragmented MP4 file of one of the owner's
// own items by a lossless repackaged version. It is not part of the product.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/ytdlp"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func main() {
	item := flag.String("item", "", "identifier of the item")
	original := flag.String("original", "", "local copy of the file that the item holds")
	upload := flag.Bool("upload", false, "send the repackaged file")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *item, *original, *upload); err != nil {
		fmt.Fprintln(os.Stderr, "failed:", err)
		os.Exit(1) //nolint:gocritic // nothing is left to clean up
	}
}

func run(ctx context.Context, item, original string, upload bool) error {
	creds, err := iarchive.LoadCredentials(os.Getenv, iarchive.DefaultConfigPaths(os.Getenv, os.Getenv("HOME")))
	if err != nil {
		return err
	}
	client, err := iarchive.New(creds)
	if err != nil {
		return err
	}
	name := filepath.Base(original)
	info, err := os.Stat(original)
	if err != nil {
		return err
	}
	sum, err := client.HoldsOriginal(ctx, item, domain.File{Name: name, Path: original})
	if err != nil {
		return err
	}
	fmt.Println(time.Now().Format(time.TimeOnly), "the item holds exactly this original:", info.Size(), sum)
	next := filepath.Join(filepath.Dir(original), "next", name)
	if err := os.MkdirAll(filepath.Dir(next), 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(next); err != nil {
		size, err := ytdlp.New(ytdlp.Options{FFmpegBinary: "ffmpeg", Env: os.Environ()}).RepackageCopy(ctx, original, next+".part.mp4")
		if err != nil {
			return err
		}
		if err := os.Rename(next+".part.mp4", next); err != nil {
			return err
		}
		fmt.Println(time.Now().Format(time.TimeOnly), "repackaged, same amount of media, size", size)
	}
	if !upload {
		return nil
	}
	if err := client.Replace(ctx, item, domain.File{Name: name, Path: next}, info.Size(), sum); err != nil {
		return err
	}
	fmt.Println(time.Now().Format(time.TimeOnly), "done")
	return nil
}
