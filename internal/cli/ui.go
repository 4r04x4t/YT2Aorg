package cli

import (
	"os"

	"github.com/4r04x4t/YT2Aorg/internal/core/i18n"
)

// ui translates the messages the commands print.
type ui struct {
	bundle *i18n.Bundle
	lang   string
}

// t returns the message for key in the current language; kv lists
// placeholder names and values in pairs.
func (u *ui) t(key string, kv ...string) string {
	var args map[string]string
	if len(kv) > 0 {
		args = make(map[string]string, len(kv)/2)
		for i := 0; i+1 < len(kv); i += 2 {
			args[kv[i]] = kv[i+1]
		}
	}
	return u.bundle.T(u.lang, key, args)
}

// yes writes a setting that is on or off.
func (u *ui) yes(on bool) string {
	if on {
		return u.t("cli.yes")
	}
	return u.t("cli.no")
}

// detectLanguage picks the language from the flag, the override in deps, or
// the environment (YT2AORG_LANG, LC_ALL, LC_MESSAGES, LANG), in that order.
func detectLanguage(flag, override string) string {
	for _, v := range []string{flag, override, os.Getenv("YT2AORG_LANG"), os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG")} {
		if v != "" {
			return i18n.Match(v)
		}
	}
	return i18n.Fallback
}
