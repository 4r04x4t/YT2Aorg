package config

import "path/filepath"

const appName = "yt2aorg"

// Paths are the directories YT2Aorg uses.
type Paths struct {
	// Config holds config.yaml.
	Config string
	// Data holds persistent state (job ledger, sessions).
	Data string
	// Work holds videos while they are downloaded and uploaded.
	Work string
	// Bin holds the external tools installed by `yt2aorg setup`.
	Bin string
}

// ConfigFile returns the path of the configuration file.
func (p Paths) ConfigFile() string {
	return filepath.Join(p.Config, "config.yaml")
}

// SecretKeyFile returns the owner-only key file used to encrypt access data.
func (p Paths) SecretKeyFile() string {
	return filepath.Join(p.Config, "secret.key")
}

// DefaultPaths returns the platform's conventional directories for goos.
// YT2AORG_HOME, when set, puts everything under one directory.
func DefaultPaths(goos string, env func(string) string, home string) Paths {
	if root := env("YT2AORG_HOME"); root != "" {
		return Paths{Config: root, Data: root, Work: filepath.Join(root, "work"), Bin: filepath.Join(root, "bin")}
	}
	var config, data, cache string
	switch goos {
	case "windows":
		config = orDefault(env("APPDATA"), filepath.Join(home, "AppData", "Roaming"))
		data = orDefault(env("LOCALAPPDATA"), filepath.Join(home, "AppData", "Local"))
		cache = data
	case "darwin":
		config = filepath.Join(home, "Library", "Application Support")
		data = config
		cache = filepath.Join(home, "Library", "Caches")
	default: // linux, freebsd and other Unix systems follow XDG
		config = orDefault(env("XDG_CONFIG_HOME"), filepath.Join(home, ".config"))
		data = orDefault(env("XDG_DATA_HOME"), filepath.Join(home, ".local", "share"))
		cache = orDefault(env("XDG_CACHE_HOME"), filepath.Join(home, ".cache"))
	}
	dataDir := filepath.Join(data, appName)
	return Paths{
		Config: filepath.Join(config, appName),
		Data:   dataDir,
		Work:   filepath.Join(cache, appName, "work"),
		Bin:    filepath.Join(dataDir, "bin"),
	}
}

// orDefault returns v, or def when v is empty.
func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
