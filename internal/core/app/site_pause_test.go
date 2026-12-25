package app

import (
	"context"
	"testing"
)

// A site with its own pause does not get the general one, whichever address of
// the site a job has.
func TestSitePacerUsesThePauseOfTheSite(t *testing.T) {
	t.Parallel()

	var general, own int
	count := func(n *int) func(context.Context) error {
		return func(context.Context) error { *n++; return nil }
	}
	pacer := &SitePacer{Pauses: map[string]func(context.Context) error{SiteKey("www.Twitch.tv"): count(&own)}}
	for _, link := range []string{
		"https://www.twitch.tv/videos/1", "https://clips.twitch.tv/Name", "https://www.twitch.tv/videos/2",
		"https://www.youtube.com/watch?v=aaaaaaaaaaa", "https://youtu.be/bbbbbbbbbbb",
	} {
		if err := pacer.wait(t.Context(), siteKey(link), count(&general)); err != nil {
			t.Fatal(err)
		}
	}
	if own != 2 || general != 1 {
		t.Errorf("own pause %d times, general pause %d times; want 2 and 1", own, general)
	}
}

func TestSiteKeyAcceptsADomain(t *testing.T) {
	t.Parallel()

	for site, want := range map[string]string{
		"twitch.tv": "twitch.tv", "clips.twitch.tv": "twitch.tv", "https://m.twitch.tv/x": "twitch.tv",
		"youtu.be": "youtube.com", "www.site.co.uk": "site.co.uk",
	} {
		if got := SiteKey(site); got != want {
			t.Errorf("SiteKey(%q) = %q, want %q", site, got, want)
		}
	}
}
