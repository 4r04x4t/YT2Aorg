package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// SitePause bounds the random pause between two queued videos of one site.
type SitePause struct {
	SleepMin Duration `yaml:"sleep_min"`
	SleepMax Duration `yaml:"sleep_max"`
}

// validate checks the pauses between two videos, in general and for single sites.
func (r RateLimit) validate() error {
	if r.SleepMin > r.SleepMax {
		return fmt.Errorf("%w: rate_limit.sleep_min is greater than sleep_max", ErrInvalid)
	}
	for _, site := range slices.Sorted(maps.Keys(r.Sites)) {
		pause := r.Sites[site]
		switch {
		case !strings.Contains(site, ".") || strings.ContainsAny(site, "/: @?#"):
			return fmt.Errorf("%w: rate_limit.sites: %q must be the name of a site, such as twitch.tv", ErrInvalid, site)
		case pause.SleepMin < 0 || pause.SleepMax < 0:
			return fmt.Errorf("%w: rate_limit.sites.%s: pauses must not be negative", ErrInvalid, site)
		case pause.SleepMin > pause.SleepMax:
			return fmt.Errorf("%w: rate_limit.sites.%s: sleep_min is greater than sleep_max", ErrInvalid, site)
		}
	}
	return nil
}
