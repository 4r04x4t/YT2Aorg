package wire

import (
	"context"
	"fmt"
	"os/user"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/privatestore"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/secretbox"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sessionfile"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// accessParts exist once per process: the login sessions, the choices for videos
// that are not for everybody, and the private folder.
type accessParts struct {
	guard    *access.Guard
	sessions *access.Sessions
	choices  *access.Choices
	folder   *privatestore.Store
	files    ports.SessionFiles
}

// newAccessParts connects them with store. onErr receives problems with notes
// about a session; it may be called from several goroutines.
func (w *wiring) newAccessParts(
	cfg config.Config,
	paths config.Paths,
	store *sqlstore.Store,
	onErr func(error),
) (*accessParts, error) {
	workDir, err := w.workDir(cfg, paths)
	if err != nil {
		return nil, err
	}
	box := &secretbox.KeyFile{Getenv: w.sys.Getenv, Path: paths.SecretKeyFile()}
	files := sessionfile.New(&access.Vault{Sessions: store, Box: box, Now: w.sys.Now}, workDir, onErr)
	files.Clean() // a killed server or command may have left a login there
	return &accessParts{
		guard:    &access.Guard{Sessions: store, Rules: store, Now: w.sys.Now, OnErr: onErr},
		sessions: &access.Sessions{Store: store, Box: box, Waiters: store, CleanUp: files.Clean, Now: w.sys.Now},
		choices:  &access.Choices{Store: store, Now: w.sys.Now},
		folder:   privatestore.New(paths.PrivateDir()),
		files:    files,
	}, nil
}

// attach gives them to an archiver. A nil receiver leaves it as it is, so that
// it uses no session and keeps nothing.
func (p *accessParts) attach(archiver *app.Archiver) {
	if p == nil {
		return
	}
	archiver.Access, archiver.Private = p.guard, p.folder
	users := []any{archiver.Resolver}
	if archiver.Extras != nil {
		users = append(users, archiver.Extras.Fetcher)
	}
	for _, user := range users {
		if user, ok := user.(sessionUser); ok {
			user.UseSessions(p.files)
		}
	}
}

// sessionUser asks a site with login sessions.
type sessionUser interface {
	UseSessions(files ports.SessionFiles)
}

var _, _ sessionUser = siteRunner{}, siteExtras{}

// localRunner archives on behalf of the administrator of this computer, whose
// login sessions it uses.
type localRunner struct {
	archiver *app.Archiver
	guard    *access.Guard
	store    *sqlstore.Store
}

// ArchiveMany implements cli.Runner. It is called once.
func (r *localRunner) ArchiveMany(ctx context.Context, urls []string, opts app.Options) (app.Report, error) {
	defer func() { _ = r.store.Close() }()
	opts.Visit = r.guard.Visit(access.Visitor{Owner: domain.OwnerOf(0)})
	return r.archiver.ArchiveMany(ctx, urls, opts)
}

// newLocalRunner builds the archiving engine for a command.
func (w *wiring) newLocalRunner(
	ctx context.Context,
	cfg config.Config,
	paths config.Paths,
	upload bool,
	onEvent func(app.Event),
) (cli.Runner, error) {
	runner, err := w.newRunner(ctx, cfg, paths, upload, onEvent)
	if err != nil {
		return nil, err
	}
	archiver, ok := runner.(*app.Archiver)
	if !ok {
		return nil, fmt.Errorf("unexpected archive runner %T", runner)
	}
	store, err := w.openJobs(ctx, cfg, paths)
	if err != nil {
		return nil, err
	}
	parts, err := w.newAccessParts(cfg, paths, store, w.reportAccess)
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	parts.attach(archiver)
	return &localRunner{archiver: archiver, guard: parts.guard, store: store}, nil
}

// reportAccess writes a problem with the notes about a session to the log
// output of a command.
func (w *wiring) reportAccess(err error) {
	if w.sys.LogOutput != nil {
		_, _ = fmt.Fprintln(w.sys.LogOutput, "yt2aorg login session:", err)
	}
}

// newAccess opens the use cases for the commands `sessions`, `private` and
// `channels set --members-only`.
func (w *wiring) newAccess(ctx context.Context, cfg config.Config, paths config.Paths) (*cli.Access, error) {
	store, err := w.openJobs(ctx, cfg, paths)
	if err != nil {
		return nil, err
	}
	parts, err := w.newAccessParts(cfg, paths, store, w.reportAccess)
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	shared := &sharedArchiver{w: w, cfg: cfg, paths: paths, access: parts}
	return &cli.Access{
		Actor: access.Actor{
			Owner: domain.OwnerOf(0), Admin: true, Name: localAdministrator(), Interface: "cli",
		},
		Sessions: parts.sessions,
		Choices:  parts.choices,
		Kept:     parts.kept(shared, w),
		Look: func(ctx context.Context, ref domain.SessionRef, link string) (domain.Info, error) {
			return shared.Probe(ctx, link, domain.FetchOptions{
				Session: ref, Proxy: cfg.Proxy, SleepRequests: cfg.RateLimit.SleepRequests.Std(),
			})
		},
		Close: store.Close,
	}, nil
}

// kept returns the use case for the private folder. The archive is built when
// something is published.
func (p *accessParts) kept(shared *sharedArchiver, w *wiring) *access.Kept {
	return &access.Kept{
		Folder: p.folder, Rules: p.choices.Store, Archive: shared, Charge: shared.chargeUpload, Now: w.sys.Now,
	}
}

// chargeUpload reserves bytes in the data cap.
func (s *sharedArchiver) chargeUpload(ctx context.Context, bytes int64) error {
	archiver, err := s.get(ctx)
	if err != nil || archiver.Budget == nil {
		return err
	}
	allowed, err := archiver.Budget.RecordIfAvailable(ctx, bytes)
	if err != nil {
		return fmt.Errorf("record data cap usage: %w", err)
	}
	if !allowed {
		return fmt.Errorf("%w: upload needs %d bytes", domain.ErrDataCap, bytes)
	}
	return nil
}

// localAdministrator names the account that runs the command, for the record of
// a confirmation.
func localAdministrator() string {
	current, err := user.Current()
	if err != nil || current.Username == "" {
		return "local administrator"
	}
	return "local administrator " + current.Username
}
