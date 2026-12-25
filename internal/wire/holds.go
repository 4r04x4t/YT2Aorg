package wire

import (
	"log/slog"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/disk"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	corebot "github.com/4r04x4t/YT2Aorg/internal/core/bot"
)

// holdDesk describes a hold of the uploads. Without a work directory it does not know the
// room, but still the rest.
func (w *wiring) holdDesk(cfg config.Config, paths config.Paths, store *sqlstore.Store) *app.HoldDesk {
	workDir, _ := w.workDir(cfg, paths)
	return &app.HoldDesk{
		Store: store, Disk: disk.Space{}, WorkDir: workDir,
		ReserveBytes: uint64(cfg.Reserve), MaxWorkBytes: uint64(cfg.MaxWork),
	}
}

func (i *interfaces) holdDesk() *app.HoldDesk { return i.w.holdDesk(i.cfg, i.paths, i.store.Store) }

// holdWatch tells the administrators about a hold. Without Telegram it writes to the log.
func (i *interfaces) holdWatch(telegramBot *corebot.Bot, logger *slog.Logger) *app.HoldWatch {
	watch := &app.HoldWatch{Desk: i.holdDesk(), OnChange: i.holdChanged, Logger: logger}
	if telegramBot != nil {
		watch.Tell = telegramBot.UploadsHeld
	}
	return watch
}
