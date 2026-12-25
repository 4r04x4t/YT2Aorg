package config

import "path/filepath"

// SecretKeyFile returns the file with the key that encrypts the saved logins. It
// is not in the data directory, so that a copy of the database alone opens
// nothing, unless YT2AORG_HOME puts both into one place.
func (p Paths) SecretKeyFile() string { return filepath.Join(p.Config, "secret.key") }

// PrivateDir returns the folder for videos that are kept and not published.
func (p Paths) PrivateDir() string { return filepath.Join(p.Data, "private") }
