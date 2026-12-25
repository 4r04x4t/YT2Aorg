package sqlstore

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

//go:embed migrations/005_access.sql
var accessSchema string

//go:embed migrations/006_needs_session.sql
var needsSessionSchema string

//go:embed migrations/007_access_owner.sql
var accessOwnerSchema string

//go:embed migrations/008_session_health.sql
var sessionHealthSchema string

//go:embed migrations/009_access_site.sql
var accessSiteSchema string

//go:embed migrations/010_pending_feed.sql
var pendingFeedSchema string

//go:embed migrations/011_backfill_state.sql
var backfillStateSchema string

//go:embed migrations/012_channel_revision.sql
var channelRevisionSchema string

//go:embed migrations/013_login_sessions.sql
var loginSessionSchema string

//go:embed migrations/014_refusals.sql
var refusalSchema string

//go:embed migrations/015_sent_uploads.sql
var sentUploadSchema string

//go:embed migrations/016_routes.sql
var routeSchema string

// allMigrations returns the steps from an empty database to schemaVersion.
func allMigrations() []string {
	return []string{
		initialSchema, siteCooldownSchema, channelSchema, liveSchema,
		accessSchema, needsSessionSchema, accessOwnerSchema, sessionHealthSchema, accessSiteSchema,
		pendingFeedSchema, backfillStateSchema, channelRevisionSchema, loginSessionSchema,
		refusalSchema, sentUploadSchema, routeSchema,
	}
}

// saveOldFormat copies the database next to itself before its format changes,
// because an older program cannot open the new one. The copy holds the jobs of now: one
// of an earlier try, after which the old program went on, gets the time at which it was
// made as its name. A copy gets its name only when it is complete, and one that is not,
// such as the rest of an interrupted start, is replaced. It returns the name of the copy,
// or "" when the format does not change.
func (s *Store) saveOldFormat(ctx context.Context, path string) (string, error) {
	var version int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return "", fmt.Errorf("read job schema version: %w", err)
	}
	if version == 0 || version >= schemaVersion {
		return "", nil
	}
	target := fmt.Sprintf("%s.v%d.bak", path, version)
	if err := s.copyTo(ctx, target, version); err != nil {
		if s.changedMeanwhile(ctx, version) && checkCopy(ctx, target, version) == nil {
			return target, nil // another process has made the copy and changed the format already
		}
		return "", fmt.Errorf("copy the job database to %s before its format changes: %w", target, err)
	}
	return target, nil
}

func (s *Store) changedMeanwhile(ctx context.Context, version int) bool {
	var now int
	return s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&now) == nil && now != version
}

// draftMark is between the name of a copy and a random part while it is written.
const draftMark = ".new-"

func (s *Store) copyTo(ctx context.Context, target string, version int) (err error) {
	removeDrafts(target, time.Hour)
	file, err := os.CreateTemp(filepath.Dir(target), filepath.Base(target)+draftMark+"*") // mode 0600
	if err != nil {
		return err
	}
	draft := file.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(draft)
		}
	}()
	if err := file.Close(); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, draft); err != nil {
		return err
	}
	if err := checkCopy(ctx, draft, version); err != nil {
		return err
	}
	if err := syncFile(draft); err != nil {
		return err
	}
	if err := takeName(ctx, draft, target, version); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(target))
}

// takeName gives a finished draft the name of the copy, unless the copy there is the
// same. A different good one keeps its content under another name.
func takeName(ctx context.Context, draft, target string, version int) error {
	if checkCopy(ctx, target, version) == nil {
		same, err := sameContent(draft, target)
		if err != nil {
			return err
		}
		if same {
			return os.Remove(draft)
		}
		info, err := os.Stat(target)
		if err != nil {
			return err
		}
		made := info.ModTime().UTC().Format("20060102T150405Z")
		if err := keepAs(target, strings.TrimSuffix(target, ".bak")+"-"+made+".bak"); err != nil {
			return err
		}
	}
	return os.Rename(draft, target)
}

// keepAs gives a file a second name, so that the first one can be replaced in one step. A
// file system without such names gets a new one. Another process may have done it.
func keepAs(path, name string) error {
	err := os.Link(path, name)
	if err == nil || errors.Is(err, os.ErrExist) {
		return nil
	}
	return os.Rename(path, name)
}

func sameContent(one, other string) (bool, error) {
	first, err := os.ReadFile(one) // #nosec G304 -- a copy of the job database
	if err != nil {
		return false, err
	}
	second, err := os.ReadFile(other) // #nosec G304 -- as above
	return err == nil && bytes.Equal(first, second), err
}

// removeDrafts deletes what an interrupted start has left. Another process may be
// writing a young one. It needs none any more once the format has changed.
func removeDrafts(target string, age time.Duration) {
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		return // making the copy reports it
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err == nil && strings.HasPrefix(entry.Name(), filepath.Base(target)+draftMark) && time.Since(info.ModTime()) >= age {
			_ = os.Remove(filepath.Join(filepath.Dir(target), entry.Name())) // the next copy tries again
		}
	}
}

func syncFile(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0) // #nosec G304 -- a copy that was just made
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

// syncDirectory makes the names in a directory survive a loss of power. Windows cannot do
// that and needs not: NTFS keeps the order of these changes.
func syncDirectory(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	file, err := os.Open(dir) // #nosec G304 -- the directory of the job database
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

// checkCopy reports why the file at path is not a whole database of that version.
func checkCopy(ctx context.Context, path string, version int) error {
	if info, err := os.Stat(path); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return errors.New("it is not a regular file")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	// Nothing else is set, because that could change the file.
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: sqliteURLPath(abs), RawQuery: "mode=ro"}).String())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var found int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&found); err != nil {
		return err
	}
	if found != version {
		return fmt.Errorf("it has the format %d", found)
	}
	var state string
	if err := db.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&state); err != nil {
		return err
	}
	if state != "ok" {
		return fmt.Errorf("it is damaged: %s", state)
	}
	return nil
}
