// Package childenv builds the narrow environment passed to child tools.
package childenv

import (
	"os"
	"strings"
)

var inherited = []string{
	"PATH", "HOME", "USERPROFILE",
	"LANG", "LC_ALL", "LC_CTYPE", "LANGUAGE", "TZ",
	"TMPDIR", "TMP", "TEMP",
	"SSL_CERT_FILE", "SSL_CERT_DIR",
	"SystemRoot", "ComSpec", "PATHEXT", "WINDIR",
	"APPDATA", "LOCALAPPDATA",
	"GOCOVERDIR",
}

var forbidden = map[string]bool{
	"YT2AORG_TELEGRAM_TOKEN": true,
	"YT2AORG_SECRET_KEY":     true,
	"IA_ACCESS_KEY_ID":       true,
	"IA_SECRET_ACCESS_KEY":   true,
}

// Environment returns an allowlisted parent environment plus explicit values
// supplied by trusted adapter wiring.
func Environment(extra []string) []string {
	values := make(map[string]string, len(inherited)+len(extra))
	order := make([]string, 0, len(inherited)+len(extra))
	for _, key := range inherited {
		if value, ok := os.LookupEnv(key); ok {
			values[key] = value
			order = append(order, key)
		}
	}
	for _, entry := range extra {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" || forbidden[key] {
			continue
		}
		if _, exists := values[key]; !exists {
			order = append(order, key)
		}
		values[key] = value
	}
	environment := make([]string, 0, len(order))
	for _, key := range order {
		environment = append(environment, key+"="+values[key])
	}
	return environment
}
