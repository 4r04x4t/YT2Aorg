package access

import (
	"cmp"
	"slices"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// Wish describes the session that a request needs.
type Wish struct {
	Owner domain.Owner
	Site  string
	Need  domain.SessionNeed
	// Prefer is the ID of a session that worked before.
	Prefer string
	// Avoid are the IDs of sessions that were tried in vain.
	Avoid []string
}

// Choose returns the session to use. Of several it takes the one with the least
// rights, so that a paid account is not spent on what any account can do, and
// among equals the one that was unused for the longest time.
func Choose(sessions []domain.Session, wish Wish, now time.Time) (domain.Session, bool) {
	fitting := slices.DeleteFunc(candidates(sessions, wish, now), func(s domain.Session) bool { return !s.Health.Usable(now) })
	if len(fitting) == 0 {
		return domain.Session{}, false
	}
	return slices.MinFunc(fitting, func(a, b domain.Session) int {
		return cmp.Or(
			cmp.Compare(rank(a, wish.Prefer), rank(b, wish.Prefer)),
			a.UsedAt.Compare(b.UsedAt),
			cmp.Compare(a.ID, b.ID),
		)
	}), true
}

// Resting returns the session that Choose would find if it did not rest, and of
// several the one that can be used again first.
func Resting(sessions []domain.Session, wish Wish, now time.Time) (domain.Session, bool) {
	resting := slices.DeleteFunc(candidates(sessions, wish, now), func(s domain.Session) bool {
		return s.Health.Usable(now) || !s.Health.Usable(s.Health.RestUntil) || s.Expired(s.Health.RestUntil)
	})
	if len(resting) == 0 {
		return domain.Session{}, false
	}
	return slices.MinFunc(resting, func(a, b domain.Session) int {
		return cmp.Or(a.Health.RestUntil.Compare(b.Health.RestUntil), cmp.Compare(a.ID, b.ID))
	}), true
}

// candidates are the sessions that fit and were not tried yet.
func candidates(sessions []domain.Session, wish Wish, now time.Time) []domain.Session {
	if _, known := wish.Owner.ID(); !known {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(sessions), func(s domain.Session) bool {
		return s.Owner != wish.Owner || !domain.SiteCovers(s.Site, wish.Site) || slices.Contains(wish.Avoid, s.ID) ||
			s.Expired(now) || !fits(s, wish.Need)
	})
}

func rank(s domain.Session, prefer string) int {
	switch {
	case s.ID == prefer:
		return 0
	case !s.Member && !s.AgeVerified:
		return 1
	case !s.Member:
		return 2
	default:
		return 3
	}
}

// fits reports whether the flags of a session promise what is needed. A session
// for certain channels is used for these only. While the channel of a video for
// members is unknown, the session may be used to find it out.
func fits(s domain.Session, need domain.SessionNeed) bool {
	if need.AgeVerified && !s.AgeVerified || need.Member && !s.Member {
		return false
	}
	return len(s.Channels) == 0 || slices.Contains(s.Channels, need.Channel) || need.Member && need.Channel == ""
}

// useOf says what a session may see in a channel.
func useOf(s domain.Session, channel string) Use {
	return Use{
		Login: true, AgeVerified: s.AgeVerified,
		Member: s.Member && (len(s.Channels) == 0 || channel != "" && slices.Contains(s.Channels, channel)),
	}
}
