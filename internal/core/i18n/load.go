package i18n

import "embed"

// locales holds the shipped catalogs, one locales/<lang>.json per language.
//
//go:embed locales/*.json
var locales embed.FS

// Load returns a Bundle with the catalogs embedded in the binary. It fails
// only if a shipped catalog is malformed, which the package tests rule out.
func Load() (*Bundle, error) {
	return loadFS(locales)
}
