package access

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type prober = func(context.Context, string, domain.FetchOptions) (domain.Info, error)

// likeness is the result of comparing what a login gets with what a visitor
// without one gets.
type likeness int

const (
	// unknown means that the answers name nothing that could be compared. The
	// video may be for some only.
	unknown likeness = iota
	same
	different
)

// likenessOf compares the two answers. That the site gives both the same ID
// proves nothing: a page can show visitors a trailer and members the whole film
// under one address. The length tells them apart. Where a length is missing, the
// media that yt-dlp would download must be the same.
func likenessOf(withLogin, without domain.Info) likeness {
	switch {
	case withLogin.ID != without.ID:
		return different
	case withLogin.Duration > 0 && without.Duration > 0:
		if without.Duration < withLogin.Duration-1 { // seconds
			return different
		}
		return same
	case running(withLogin) && running(without) && !domain.NamedByFile(withLogin.Extractor):
		// A running stream has no length, and its addresses and formats can be other
		// ones for every request. The ID of the site names this very stream.
		return same
	}
	return compareMedia(mediaOf(withLogin), mediaOf(without))
}

func running(info domain.Info) bool { return info.IsLive || info.LiveStatus == "is_live" }

// medium is one file or stream that yt-dlp has selected.
type medium struct {
	FormatID string `json:"format_id"`
	URL      string `json:"url"`
	Manifest string `json:"manifest_url"`
	Filesize int64  `json:"filesize"`
}

func mediaOf(info domain.Info) []medium {
	var raw struct {
		medium
		Requested []medium `json:"requested_formats"`
	}
	// A document that cannot be read names nothing.
	if json.Unmarshal(info.Raw, &raw) != nil {
		return nil
	}
	if len(raw.Requested) > 0 {
		return raw.Requested
	}
	if raw.address() == "" {
		return nil
	}
	return []medium{raw.medium}
}

func (m medium) address() string {
	if m.URL != "" {
		return m.URL
	}
	return m.Manifest
}

func compareMedia(withLogin, without []medium) likeness {
	switch {
	case len(withLogin) == 0 || len(without) == 0:
		return unknown
	case len(withLogin) != len(without):
		return different
	}
	result := same
	for i, m := range withLogin {
		switch compareMedium(m, without[i]) {
		case different:
			return different
		case unknown:
			result = unknown
		}
	}
	return result
}

func compareMedium(a, b medium) likeness {
	hostA, pathA, fileA := place(a.address())
	hostB, pathB, fileB := place(b.address())
	switch {
	case a.Filesize > 0 && b.Filesize > 0:
		if a.Filesize != b.Filesize {
			return different
		}
		return same
	case pathA == "" || pathB == "":
		return unknown
	case hostA == hostB && pathA == pathB:
		return same
	case a.FormatID != b.FormatID || fileA != fileB:
		return different
	}
	// The same file name in another place: many sites make a new address for every
	// request, but a trailer can lie there as well.
	return unknown
}

// place splits an address without its query, which often holds a signature.
func place(address string) (host, path, file string) {
	u, err := url.Parse(address)
	if err != nil {
		return "", "", ""
	}
	path = u.EscapedPath()
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			return u.Host, path, path[i+1:]
		}
	}
	return u.Host, path, path
}

// errNotTheSame is the reason when a visitor without the login gets an answer
// that may be about less than the login gets.
var errNotTheSame = errors.New("it shows something there, but not whether that is the whole video")

// askMember finds out whether a visitor without a login was shown the whole
// video. Many sites show visitors a trailer without a word about it, and it would
// be archived in the place of the film. It asks only when the user has a login
// that is marked for members and wants to have their videos.
//
// When the login gets another video, fetch and info describe that one, and it
// counts as members-only.
func (v *Visit) askMember(
	ctx context.Context, state *linkState, link string, fetch *domain.FetchOptions, info *domain.Info, probe prober,
) (unclear, err error) {
	members := state.content.Then(ContentOf(link, *info))
	members.Audience = Members
	rules, err := v.guard.rules(ctx)
	if err != nil || !MayMatter(rules, members) {
		return nil, err
	}
	session, found, err := v.choose(ctx, state, members.need())
	if err != nil || !found {
		return nil, err
	}
	// From here on the session is the one in use, so that it rests after a bot check.
	v.take(state, session)
	with := withSession(*fetch, session)
	shown, err := probe(ctx, link, with)
	if refusal, refused := ContentOfError(err); refused {
		v.refused(ctx, state, refusal)
		v.forget(state)
		return nil, nil // this login gets less than everybody
	}
	if err != nil {
		return nil, err
	}
	if AudienceOf(shown.Availability) == Unstated {
		switch likenessOf(shown, *info) {
		case same:
			v.worked(ctx, state)
			v.forget(state)
			return nil, nil
		case different:
			state.content = members
		case unknown:
			state.content.Audience, unclear = Unclear, unclearBecause(errNotTheSame)
		}
	}
	*fetch, *info = with, shown
	return unclear, nil
}
