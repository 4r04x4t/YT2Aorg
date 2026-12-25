package wire

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// errKeysNotRead reports a file that was written but gives other keys, for
// example because its section is called [S3] instead of [s3].
var errKeysNotRead = errors.New("the file does not give back the keys that were written")

// keyVault stores the archive.org keys where `yt2aorg setup` does, and swaps
// them in the running archiver.
type keyVault struct {
	w      *wiring
	shared *sharedArchiver

	mu sync.Mutex
	// used are the keys that the archiver has, or will find when it is built.
	used iarchive.Credentials
}

func (w *wiring) newKeyVault(shared *sharedArchiver) *keyVault {
	vault := &keyVault{w: w, shared: shared}
	if creds, err := w.credentials(); err == nil {
		vault.used = creds
	}
	return vault
}

// Place implements ports.KeyVault.
func (v *keyVault) Place() ports.KeyPlace {
	creds, err := v.w.credentials()
	switch {
	case err == nil && creds.Source == iarchive.SourceEnv:
		return ports.KeyPlace{Present: true, Environment: true}
	case err == nil:
		return ports.KeyPlace{Present: true, Path: creds.Source}
	default:
		return ports.KeyPlace{Path: v.path()}
	}
}

// path is the file that SaveCredentials writes.
func (v *keyVault) path() string {
	home, err := v.w.sys.Home()
	if err != nil {
		home = ""
	}
	if candidates := iarchive.DefaultConfigPaths(v.w.sys.Getenv, home); len(candidates) > 0 {
		return filepath.Clean(candidates[0])
	}
	return ""
}

// Check implements ports.KeyVault with a client of its own, so that keys that
// are refused never reach the archiver.
func (v *keyVault) Check(ctx context.Context, access, secret string) error {
	client, err := iarchive.New(iarchive.Credentials{AccessKey: access, SecretKey: secret},
		append([]iarchive.Option{iarchive.WithUserAgent("YT2Aorg/" + v.w.info.Version)}, v.w.sys.ArchiveOptions...)...)
	if err != nil {
		return err
	}
	return client.CheckKeys(ctx)
}

// Save implements ports.KeyVault.
func (v *keyVault) Save(ctx context.Context, access, secret string) (string, error) {
	path, err := v.w.SaveCredentials(ctx, access, secret)
	if err != nil {
		return v.path(), err
	}
	creds, err := v.w.credentials()
	if err != nil {
		return path, err
	}
	if creds.AccessKey != access || creds.SecretKey != secret {
		return path, errKeysNotRead
	}
	v.use(creds)
	return path, nil
}

// Reload implements ports.KeyVault.
func (v *keyVault) Reload(context.Context) (bool, error) {
	creds, err := v.w.credentials()
	if errors.Is(err, iarchive.ErrNoCredentials) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	v.mu.Lock()
	same := creds.AccessKey == v.used.AccessKey && creds.SecretKey == v.used.SecretKey
	v.mu.Unlock()
	if same {
		return false, nil
	}
	v.use(creds)
	return true, nil
}

func (v *keyVault) use(creds iarchive.Credentials) {
	v.mu.Lock()
	v.used = creds
	v.mu.Unlock()
	v.shared.useKeys(creds)
}

// useKeys gives new keys to the running archiver. One that was not built yet
// finds them by itself. A request that is being sent keeps the old keys.
func (s *sharedArchiver) useKeys(creds iarchive.Credentials) {
	s.mu.Lock()
	archiver := s.real
	s.mu.Unlock()
	if archiver == nil {
		return
	}
	if client, ok := archiver.Store.(interface {
		UseCredentials(iarchive.Credentials)
	}); ok {
		client.UseCredentials(creds)
	}
	archiver.ForgetKeyCheck()
}

// keyAnswer is what archive.org said to the running archiver about the keys.
func (s *sharedArchiver) keyAnswer() string {
	s.mu.Lock()
	archiver := s.real
	s.mu.Unlock()
	if archiver == nil {
		return ""
	}
	return archiver.KeyAnswer()
}

var _ ports.KeyVault = (*keyVault)(nil)
