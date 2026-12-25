package links

// SingleVideo returns the canonical address of a link that names one video of
// YouTube or Twitch. Nothing has to be listed to find it, and every form of the
// link has the same address. ok is false for every other link.
func SingleVideo(raw string) (canonical string, ok bool) {
	if target, ok := Twitch(raw); ok {
		return target.Canonical, target.Kind == TwitchVideo || target.Kind == TwitchClip
	}
	target, err := Parse(raw)
	if err != nil || target.Kind != KindVideo {
		return "", false
	}
	return target.Canonical, true
}
