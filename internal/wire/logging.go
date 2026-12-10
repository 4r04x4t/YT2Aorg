package wire

import (
	"fmt"
	"io"
	"log/slog"

	"github.com/4r04x4t/YT2Aorg/internal/config"
)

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
