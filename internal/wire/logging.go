package wire

import (
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// logArchiveWait tells about every wait of an upload for the overloaded archive,
// which can take hours in which nothing else happens. The reason comes from the
// archive and holds no account names or keys.
func logArchiveWait(logger *slog.Logger) func(iarchive.BusyNotice) {
	return func(n iarchive.BusyNotice) {
		logger.Warn("archive.org is overloaded, the upload waits",
			"url", n.URL, "status", n.Status, "code", n.Code, "reason", n.Reason, "try", n.Try,
			"wait", n.Wait.Round(time.Second), "waited", n.Waited.Round(time.Second), "patience", n.Patience,
			"help", "you do not have to do anything; the upload goes on by itself after each wait")
	}
}

func (w *wiring) serverLogger(cfg config.Config) (*slog.Logger, error) {
	var level slog.Level
	switch cfg.Log.Level {
	case "debug":
		level = slog.LevelDebug
	case "info":
		level = slog.LevelInfo
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		return nil, fmt.Errorf("log.level %q is not supported", cfg.Log.Level)
	}
	output := w.sys.LogOutput
	if output == nil {
		output = io.Discard
	}
	options := &slog.HandlerOptions{Level: level}
	var handler slog.Handler
	switch cfg.Log.Format {
	case "text":
		handler = slog.NewTextHandler(output, options)
	case "json":
		handler = slog.NewJSONHandler(output, options)
	default:
		return nil, fmt.Errorf("log.format %q is not supported", cfg.Log.Format)
	}
	return slog.New(handler), nil
}

// addressRE finds web addresses: scheme, user name with password, host, and the
// rest up to a character that ends an address in a text.
var addressRE = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)(?:[^\s/?#"'<>]*@)?([^\s/?#"'<>]*)([/?#][^\s"'<>]*)?`)

// withoutAddresses shortens every web address in text to its host. The rest can
// name a person, such as the photo of a chat user, or carry a signature.
func withoutAddresses(text string) string {
	return addressRE.ReplaceAllStringFunc(text, func(address string) string {
		parts := addressRE.FindStringSubmatch(address)
		if parts[3] == "" {
			return parts[1] + parts[2]
		}
		return parts[1] + parts[2] + "/…"
	})
}

// logObserverError reports why a check of a watched channel failed.
func logObserverError(logger *slog.Logger) func(error) {
	return func(err error) {
		logger.Error("observer check failed", "error", withoutAddresses(err.Error()))
	}
}

// logYtDlpWarning reports what yt-dlp left out although a call succeeded, such
// as a subtitle or a listed video without a link.
func logYtDlpWarning(logger *slog.Logger) func(string) {
	return func(text string) {
		if logger != nil {
			logger.Warn("yt-dlp left something out", "detail", withoutAddresses(text))
		}
	}
}
