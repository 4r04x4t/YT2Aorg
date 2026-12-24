package iarchive

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Environment variables that hold the IA-S3 keys. They take precedence over
// any configuration file, like in the internetarchive Python tool.
const (
	EnvAccessKey  = "IA_ACCESS_KEY_ID"
	EnvSecretKey  = "IA_SECRET_ACCESS_KEY"
	EnvConfigFile = "IA_CONFIG_FILE"
)

// SourceEnv is the Credentials.Source of keys read from the environment.
const SourceEnv = "env"

// redacted replaces every secret value in output.
const redacted = "****"

// ErrNoCredentials reports that no complete pair of IA-S3 keys was found.
var ErrNoCredentials = errors.New("internet archive credentials not found")

// Credentials are the IA-S3 keys of an archive.org account
// (https://archive.org/account/s3.php). They print as "****" with every
// fmt verb so they cannot leak into logs by accident.
type Credentials struct {
	AccessKey string
	SecretKey string
	// Source is SourceEnv or the path of the configuration file the keys
	// were read from.
	Source string
	// InsecureFile reports that the configuration file is readable by the
	// group or by other users (Unix only). Callers should warn about it.
	InsecureFile bool
}

// String returns a redacted description that never contains the keys.
func (c Credentials) String() string {
	if c.AccessKey == "" && c.SecretKey == "" {
		return "Credentials{empty}"
	}
	return "Credentials{AccessKey: " + redacted + ", SecretKey: " + redacted + ", Source: " + c.Source + "}"
}

// GoString is the %#v form; it is redacted like String.
func (c Credentials) GoString() string { return c.String() }

// DefaultConfigPaths returns the configuration files the internetarchive
// tool reads, in order: $IA_CONFIG_FILE, ~/.config/internetarchive/ia.ini,
// ~/.config/ia.ini and ~/.ia. Paths under an empty home are left out.
func DefaultConfigPaths(env func(string) string, home string) []string {
	var paths []string
	if p := env(EnvConfigFile); p != "" {
		paths = append(paths, p)
	}
	if home != "" {
		paths = append(paths,
			filepath.Join(home, ".config", "internetarchive", "ia.ini"),
			filepath.Join(home, ".config", "ia.ini"),
			filepath.Join(home, ".ia"),
		)
	}
	return paths
}

// LoadCredentials reads the IA-S3 keys from the environment when both
// IA_ACCESS_KEY_ID and IA_SECRET_ACCESS_KEY are set, or else from the first
// existing file of configPaths, an ia.ini with an [s3] section holding access
// and secret. A lone environment variable is ignored, and so is white space
// around a key, such as the newline of a secret file. It returns
// ErrNoCredentials when no complete pair is found.
func LoadCredentials(env func(string) string, configPaths []string) (Credentials, error) {
	access, secret := strings.TrimSpace(env(EnvAccessKey)), strings.TrimSpace(env(EnvSecretKey))
	if access != "" && secret != "" {
		return Credentials{AccessKey: access, SecretKey: secret, Source: SourceEnv}, nil
	}
	hint := "set " + EnvAccessKey + " and " + EnvSecretKey + " or run setup"
	if access != "" || secret != "" {
		hint = "only one of " + EnvAccessKey + " and " + EnvSecretKey + " is set; set both or run setup"
	}
	for _, p := range configPaths {
		if p == "" {
			continue
		}
		c, err := loadConfigFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		return c, err
	}
	return Credentials{}, fmt.Errorf("%w: %s", ErrNoCredentials, hint)
}

func loadConfigFile(path string) (Credentials, error) {
	f, err := os.Open(path) // #nosec G304 -- the path is a configuration file chosen by the user
	if err != nil {
		return Credentials{}, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Credentials{}, fmt.Errorf("stat %s: %w", path, err)
	}
	c, err := parseIAConfig(f)
	if err != nil {
		return Credentials{}, fmt.Errorf("read %s: %w", path, err)
	}
	if c.AccessKey == "" || c.SecretKey == "" {
		return Credentials{}, fmt.Errorf("%w: %s has no access and secret in [s3]", ErrNoCredentials, path)
	}
	c.Source = path
	c.InsecureFile = runtime.GOOS != "windows" && st.Mode().Perm()&0o044 != 0
	return c, nil
}

// parseIAConfig reads access and secret from the [s3] section of an INI file.
func parseIAConfig(f *os.File) (Credentials, error) {
	var c Credentials
	section := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "" || line[0] == ';' || line[0] == '#':
			continue
		case line[0] == '[' && strings.HasSuffix(line, "]"):
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || section != "s3" {
			continue
		}
		switch strings.TrimSpace(key) {
		case "access":
			c.AccessKey = strings.TrimSpace(value)
		case "secret":
			c.SecretKey = strings.TrimSpace(value)
		}
	}
	return c, sc.Err()
}
