package links

import (
	"net/url"
	"strings"
)

// Site names the website behind a link, for everything that concerns the whole
// site, such as the pause between two requests or after a bot check: the domain
// without its subdomains, and one name for all hosts of YouTube. A text without
// a host stands for itself.
func Site(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return raw
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	switch host {
	case "youtu.be", "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		return "youtube.com"
	}
	labels := strings.Split(host, ".")
	if len(labels) <= 2 {
		return host
	}
	keep := 2
	switch strings.Join(labels[len(labels)-2:], ".") {
	case "co.uk", "org.uk", "com.au", "co.jp", "co.nz", "com.br":
		keep = 3
	}
	return strings.Join(labels[len(labels)-keep:], ".")
}
