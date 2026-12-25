package wire

import (
	"fmt"
	"io"
	"log/slog"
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
			"wait", n.Wait.Round(time.Second), "waited", n.Waited.Round(time.Second), "patience", n.Patience)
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
