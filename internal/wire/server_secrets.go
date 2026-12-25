package wire

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/secretbox"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/supportbundle"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/webstate"
	"github.com/4r04x4t/YT2Aorg/internal/config"
)

// minCookie is the length from which the value of a cookie counts as a secret. Shorter
// ones are settings such as "en" or "1".
const minCookie = 8

// fileSecrets adds the secrets that lie in files of the server or in its environment.
func (w *wiring) fileSecrets(cfg config.Config, paths config.Paths, sealed []string, known *supportbundle.Known) error {
	add := func(values ...string) { known.Secrets = append(known.Secrets, values...) }
	for _, name := range []string{iarchive.EnvAccessKey, iarchive.EnvSecretKey} {
		add(w.sys.Getenv(name))
	}
	addToken := func(token string) {
		token = strings.TrimSpace(token)
		number, rest, _ := strings.Cut(token, ":")
		add(token, number, rest)
	}
	addToken(w.sys.Getenv("YT2AORG_TELEGRAM_TOKEN"))
	home, _ := w.sys.Home()
	token, err := telegramTokenPath(cfg.Telegram.TokenFile, paths.Config)
	if err != nil {
		return err
	}
	files := map[string]func(string){
		token: addToken,
		// The service reads this file besides, see deploy/systemd/yt2aorg.service.
		filepath.Join(paths.Config, "telegram.env"): func(text string) {
			for line := range strings.Lines(text) {
				_, value, _ := strings.Cut(line, "=")
				addToken(strings.Trim(strings.TrimSpace(value), `"'`))
			}
		},
		paths.SecretKeyFile(): func(text string) {
			add(hex.EncodeToString([]byte(text)), base64.StdEncoding.EncodeToString([]byte(text)))
		},
		filepath.Join(webstate.Path(paths.Data), "sessions.json"): func(text string) { add(jsonTexts(text)...) },
	}
	if cfg.Cookies != "" {
		files[cfg.Cookies] = func(text string) { add(cookieValues(text)...) }
	}
	for _, path := range iarchive.DefaultConfigPaths(w.sys.Getenv, home) {
		if path != "" {
			files[path] = func(text string) { add(iniSecrets(text)...) }
		}
	}
	for path, use := range files {
		content, err := os.ReadFile(path) // #nosec G304 -- the server's own files
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		use(string(content))
	}
	return w.openLogins(paths, sealed, add)
}

// openLogins adds the cookies of the saved logins. Without the key nobody can read
// them, so they cannot be anywhere else either.
func (w *wiring) openLogins(paths config.Paths, sealed []string, add func(...string)) error {
	if len(sealed) == 0 {
		return nil
	}
	key, err := secretbox.LoadKey(w.sys.Getenv, paths.SecretKeyFile())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	box, err := secretbox.New(key)
	if err != nil {
		return err
	}
	for _, one := range sealed {
		if plain, err := box.Open(one); err == nil {
			add(cookieValues(string(plain))...)
		}
	}
	return nil
}

// cookieValues returns the values in a cookies.txt.
func cookieValues(text string) (values []string) {
	for line := range strings.Lines(text) {
		fields := strings.Split(strings.TrimRight(line, "\r\n"), "\t")
		if len(fields) == 7 && len(fields[6]) >= minCookie {
			values = append(values, fields[6])
		}
	}
	return values
}

// iniSecrets returns the keys and the login in an ia.ini. The tool "ia" writes the name
// and the e-mail address of the account there, too.
func iniSecrets(text string) (values []string) {
	section := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = strings.ToLower(strings.Trim(line, "[] "))
			continue
		}
		name, value, _ := strings.Cut(line, "=")
		if section != "s3" && section != "cookies" && strings.TrimSpace(name) != "screenname" {
			continue
		}
		value, _, _ = strings.Cut(strings.TrimSpace(value), ";") // the attributes of a cookie
		values = append(values, value)
		if plain, err := url.QueryUnescape(value); err == nil && plain != value {
			name, _, _ := strings.Cut(plain, "@")
			values = append(values, plain, name)
		}
	}
	return values
}

// jsonTexts returns every text in a JSON file that is long enough for a login.
func jsonTexts(text string) (values []string) {
	var walk func(any)
	walk = func(value any) {
		switch value := value.(type) {
		case string:
			if len(value) >= 20 && !strings.ContainsAny(value, " :") { // no time
				values = append(values, value)
			}
		case []any:
			for _, one := range value {
				walk(one)
			}
		case map[string]any:
			for name, one := range value {
				walk(name)
				walk(one)
			}
		}
	}
	var content any
	if json.Unmarshal([]byte(text), &content) == nil {
		walk(content)
	}
	return values
}
