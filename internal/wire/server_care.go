package wire

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	telegramadapter "github.com/4r04x4t/YT2Aorg/internal/adapters/telegram"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// serverCare implements cli.ServerCare.
type serverCare struct{ w *wiring }

var _ cli.ServerCare = serverCare{}

// Overview implements cli.ServerCare.
func (c serverCare) Overview(ctx context.Context, cfg config.Config, paths config.Paths) (cli.ServerOverview, error) {
	path, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return cli.ServerOverview{}, err
	}
	overview, err := sqlstore.Overview(ctx, path, c.w.now())
	if err != nil {
		return cli.ServerOverview{}, err
	}
	work, err := c.w.workDir(cfg, paths)
	if err != nil {
		return cli.ServerOverview{}, err
	}
	return cli.ServerOverview{
		QueueOverview: overview,
		Downloads:     foldersIn(work, "yt2aorg-kept-"),
		Private:       foldersIn(paths.PrivateDir(), ""),
	}, nil
}

// foldersIn sums up the folders in dir whose names begin with prefix. It follows no
// links, and counts what it can read.
func foldersIn(dir, prefix string) (total cli.FolderTotal) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return total
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		total.Count++
		_ = filepath.WalkDir(filepath.Join(dir, entry.Name()), func(_ string, file fs.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // the rest still counts
			}
			if info, err := file.Info(); err == nil && info.Mode().IsRegular() {
				total.Bytes += info.Size()
			}
			return nil
		})
	}
	return total
}

// Backup implements cli.ServerCare.
func (c serverCare) Backup(
	ctx context.Context, cfg config.Config, paths config.Paths, out io.Writer,
) (saved cli.ServerBackup, err error) {
	path, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return saved, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(path), ".yt2aorg-backup-")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return saved, err // no folder, no job list
		}
		return saved, fmt.Errorf("back up the job list: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	draft := filepath.Join(dir, "jobs.sqlite")
	if saved.Format, err = sqlstore.Backup(ctx, path, draft); err != nil {
		return saved, err
	}
	file, err := os.Open(draft) // #nosec G304 -- the copy that was just made
	if err != nil {
		return saved, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	sum := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, sum), file); err != nil {
		return saved, fmt.Errorf("write the copy of the job list: %w", err)
	}
	saved.SHA256 = hex.EncodeToString(sum.Sum(nil))
	return saved, nil
}

// PutBack implements cli.ServerCare.
func (c serverCare) PutBack(ctx context.Context, cfg config.Config, paths config.Paths, in io.Reader) error {
	path, err := jobDatabasePath(cfg.Server.Database, paths.Data)
	if err != nil {
		return err
	}
	draft, err := os.CreateTemp(filepath.Dir(path), ".yt2aorg-restore-*") // mode 0600
	if err != nil {
		return fmt.Errorf("put back the job list: %w", err)
	}
	defer func() { _ = os.Remove(draft.Name()) }()
	_, err = io.Copy(draft, in)
	if err := errors.Join(err, draft.Sync(), draft.Close()); err != nil {
		return fmt.Errorf("put back the job list: %w", err)
	}
	return sqlstore.PutBack(ctx, draft.Name(), path)
}

// firstConfig is the config.yaml of a new server. The usual pauses are for a computer
// at home; YouTube asked rented servers for a bot check when they kept to them.
const firstConfig = `# Settings of the YT2Aorg server. All of them are explained in
# https://github.com/4r04x4t/YT2Aorg/blob/main/docs/config.md
# Restart the server after a change: sudo systemctl restart yt2aorg

# The pause between two videos of the same site.
rate_limit:
  sleep_min: 3m
  sleep_max: 6m
`

// Prepare implements cli.ServerCare.
func (c serverCare) Prepare(paths config.Paths) (created bool, err error) {
	if _, err := os.Lstat(filepath.Join(paths.Data, queueFile)); err == nil {
		return false, nil // no new server, and its owner did not ask for other pauses
	}
	path := paths.ConfigFile()
	if err := ensureDirs(filepath.Dir(path)); err != nil {
		return false, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- the user's own config.yaml
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	_, err = file.WriteString(firstConfig)
	if err := errors.Join(err, file.Close()); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	return true, nil
}

// HasBot implements cli.ServerCare.
func (c serverCare) HasBot(cfg config.Config, paths config.Paths) bool {
	path, err := telegramTokenPath(cfg.Telegram.TokenFile, paths.Config)
	return err == nil && !tokenMissing(c.w.sys.Getenv, path)
}

var botTokenRE = regexp.MustCompile(`^\d{5,}:[A-Za-z0-9_-]{30,}$`)

// errBotToken never repeats what was typed.
var errBotToken = errors.New("this is no Telegram token: it consists of a number, a colon and at least 30 letters; nothing was stored. " +
	"Copy it again from @BotFather and run the installer again")

// SaveBot implements cli.ServerCare.
func (c serverCare) SaveBot(cfg config.Config, paths config.Paths, token string, admin int64) error {
	if !botTokenRE.MatchString(token) {
		return errBotToken
	}
	path, err := telegramTokenPath(cfg.Telegram.TokenFile, paths.Config)
	if err != nil {
		return err
	}
	if err := writePrivate(path, []byte(token+"\n")); err != nil {
		return err
	}
	if _, err := telegramadapter.LoadToken(func(string) string { return "" }, path); err != nil {
		return err
	}
	if admin == 0 {
		return nil
	}
	return addBotUser(paths.ConfigFile(), admin)
}

// addBotUser writes the first user of the bot into config.yaml and leaves the rest of
// the file as it is.
func addBotUser(path string, admin int64) error {
	old, err := os.ReadFile(path) // #nosec G304 -- the user's own config.yaml
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	var sections map[string]any
	if err := yaml.Unmarshal(old, &sections); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	for name := range sections {
		if name == "telegram" || strings.HasPrefix(name, "telegram.") {
			return cli.ErrBotSettings
		}
	}
	text := strings.TrimRight(string(old), "\n")
	if text != "" {
		text += "\n\n"
	}
	text += "# Who may use the Telegram bot.\ntelegram:\n  users:\n    - id: " + strconv.FormatInt(admin, 10) + "\n      role: admin\n"
	draft := path + ".new"
	if err := writePrivate(draft, []byte(text)); err != nil {
		return err
	}
	if _, _, err := config.Load(draft); err != nil {
		return errors.Join(fmt.Errorf("add the user of the bot to %s: %w", path, err), os.Remove(draft))
	}
	return os.Rename(draft, path)
}

// writePrivate writes a file that only its owner can read, in one step.
func writePrivate(path string, content []byte) error {
	draft, err := os.CreateTemp(filepath.Dir(path), ".new-*") // mode 0600
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer func() { _ = os.Remove(draft.Name()) }()
	_, err = draft.Write(content)
	if err := errors.Join(err, draft.Sync(), draft.Close()); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(draft.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
