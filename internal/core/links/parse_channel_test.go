package links

import (
	"errors"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const (
	clipID = "UgkxU2HSeGL_NvmDJ-nQJrlLwllwMDBdGZFs"
	postID = "UgkxZ0Vj3ZqgJp5x2xWvfvVZdcq9oqYjJ6vn"
)

func playlist(id string) Target {
	return Target{Kind: KindPlaylist, PlaylistID: id, Canonical: "https://www.youtube.com/playlist?list=" + id}
}

func byHandle(handle string, section Section) Target {
	t := Target{Kind: KindChannel, Handle: handle, Section: section, Canonical: "https://www.youtube.com/@" + handle}
	if section != "" {
		t.Canonical += "/" + string(section)
	}
	return t
}

func byID(section Section) Target {
	t := Target{Kind: KindChannel, ChannelID: channelID, Section: section, Canonical: "https://www.youtube.com/channel/" + channelID}
	if section != "" {
		t.Canonical += "/" + string(section)
	}
	return t
}

func legacy(path string, section Section) Target {
	t := Target{Kind: KindChannel, Section: section, Canonical: "https://www.youtube.com/" + path}
	if section != "" {
		t.Canonical += "/" + string(section)
	}
	return t
}

func TestParsePlaylist(t *testing.T) {
	runParseCases(t, []parseCase{
		{"playlist", listURL, playlist(listID)},
		{"playlist tracking", listURL + "&si=abc&feature=share", playlist(listID)},
		{"playlist mobile", "https://m.youtube.com/playlist?list=" + listID, playlist(listID)},
		{"playlist music", "https://music.youtube.com/playlist?list=OLAK5uy_kXyz", playlist("OLAK5uy_kXyz")},
		{"playlist no scheme", "youtube.com/playlist?list=" + listID, playlist(listID)},
		{"watch with list only", "https://www.youtube.com/watch?list=" + listID, playlist(listID)},
		{"embed videoseries", "https://www.youtube.com/embed/videoseries?list=" + listID, playlist(listID)},
	})
}

func TestParseChannel(t *testing.T) {
	runParseCases(t, []parseCase{
		{"handle", "https://www.youtube.com/@jawed", byHandle("jawed", "")},
		{"handle trailing slash", "https://www.youtube.com/@jawed/", byHandle("jawed", "")},
		{"handle uppercase host", "HTTPS://WWW.YOUTUBE.COM/@jawed", byHandle("jawed", "")},
		{"handle mobile", "https://m.youtube.com/@jawed?si=x", byHandle("jawed", "")},
		{"handle no scheme", "youtube.com/@jawed", byHandle("jawed", "")},
		{"handle with dot dash underscore", "https://www.youtube.com/@a.b-c_d", byHandle("a.b-c_d", "")},
		{"bare handle", "@jawed", byHandle("jawed", "")},
		{"bare handle with section", "@jawed/shorts", byHandle("jawed", SectionShorts)},
		{"handle videos", "https://www.youtube.com/@jawed/videos", byHandle("jawed", SectionVideos)},
		{"handle shorts", "https://www.youtube.com/@jawed/shorts", byHandle("jawed", SectionShorts)},
		{"handle streams", "https://www.youtube.com/@jawed/streams", byHandle("jawed", SectionStreams)},
		{"handle playlists", "https://www.youtube.com/@jawed/playlists", byHandle("jawed", SectionPlaylists)},
		{"handle podcasts", "https://www.youtube.com/@jawed/podcasts", byHandle("jawed", SectionPodcasts)},
		{"handle releases", "https://www.youtube.com/@jawed/releases", byHandle("jawed", SectionReleases)},
		{"handle courses", "https://www.youtube.com/@jawed/courses", byHandle("jawed", SectionCourses)},
		{"handle posts", "https://www.youtube.com/@jawed/posts", byHandle("jawed", SectionPosts)},
		{"handle community", "https://www.youtube.com/@jawed/community", byHandle("jawed", SectionPosts)},
		{"handle featured", "https://www.youtube.com/@jawed/featured", byHandle("jawed", "")},
		{"handle section trailing slash", "https://www.youtube.com/@jawed/videos/", byHandle("jawed", SectionVideos)},
		{"handle section uppercase", "https://www.youtube.com/@jawed/Videos", byHandle("jawed", SectionVideos)},
		{"non-ASCII handle", "https://www.youtube.com/@%C3%A1rv%C3%ADzt%C5%B1r%C5%91", Target{
			Kind: KindChannel, Handle: "árvíztűrő", Canonical: "https://www.youtube.com/@%C3%A1rv%C3%ADzt%C5%B1r%C5%91",
		}},
		{"channel id", "https://www.youtube.com/channel/" + channelID, byID("")},
		{"channel id music", "https://music.youtube.com/channel/" + channelID, byID("")},
		{"channel id browse", "https://music.youtube.com/browse/" + channelID, byID("")},
		{"channel id videos", "https://www.youtube.com/channel/" + channelID + "/videos", byID(SectionVideos)},
		{"channel id streams", "https://youtube.com/channel/" + channelID + "/streams?si=x", byID(SectionStreams)},
		{"channel id community", "https://www.youtube.com/channel/" + channelID + "/community", byID(SectionPosts)},
		{"channel id featured", "https://www.youtube.com/channel/" + channelID + "/featured", byID("")},
		{"custom name", "https://www.youtube.com/c/JawedKarim", legacy("c/JawedKarim", "")},
		{"custom name shorts", "https://www.youtube.com/c/JawedKarim/shorts", legacy("c/JawedKarim", SectionShorts)},
		{"user name", "https://www.youtube.com/user/jawed", legacy("user/jawed", "")},
		{"user name videos", "https://www.youtube.com/user/jawed/videos/", legacy("user/jawed", SectionVideos)},
	})
}

func TestParseClipPostAndLive(t *testing.T) {
	runParseCases(t, []parseCase{
		{"clip", "https://www.youtube.com/clip/" + clipID, Target{
			Kind: KindClip, ClipID: clipID, Canonical: "https://www.youtube.com/clip/" + clipID,
		}},
		{"clip tracking", "youtube.com/clip/" + clipID + "?si=x", Target{
			Kind: KindClip, ClipID: clipID, Canonical: "https://www.youtube.com/clip/" + clipID,
		}},
		{"post", "https://www.youtube.com/post/" + postID, Target{
			Kind: KindPost, PostID: postID, Canonical: "https://www.youtube.com/post/" + postID,
		}},
		{"legacy community post", "https://www.youtube.com/channel/" + channelID + "/community?lb=" + postID, Target{
			Kind: KindPost, PostID: postID, ChannelID: channelID, Canonical: "https://www.youtube.com/post/" + postID,
		}},
		{"handle current live is left to yt-dlp", "https://www.youtube.com/@jawed/live", Target{
			Kind: KindOther, Handle: "jawed", Canonical: "https://www.youtube.com/@jawed/live",
		}},
		{"channel id current live is left to yt-dlp", "https://www.youtube.com/channel/" + channelID + "/live", Target{
			Kind: KindOther, ChannelID: channelID, Canonical: "https://www.youtube.com/channel/" + channelID + "/live",
		}},
	})
}

func TestParseChannelErrors(t *testing.T) {
	tests := []string{
		"@",
		"@bad handle",
		"@bad!handle",
		"https://www.youtube.com/@",
		"https://www.youtube.com/@jawed/about",
		"https://www.youtube.com/@jawed/videos/extra",
		"https://www.youtube.com/@" + strings.Repeat("a", 101),
		"https://www.youtube.com/channel/",
		"https://www.youtube.com/channel/UCshort",
		"https://www.youtube.com/channel/XX4QobU6STFB0P71PMvOGN5A",
		"https://music.youtube.com/browse/VLPL1234",
		"https://www.youtube.com/c/",
		"https://www.youtube.com/user/bad!name",
		"youtube.com/c/..",
		"https://www.youtube.com/c/.",
		"https://www.youtube.com/user/../videos",
		"https://www.youtube.com/c/./videos",
		"https://www.youtube.com/c/.../shorts",
		"https://www.youtube.com/playlist",
		"https://www.youtube.com/playlist?list=X",
		"https://www.youtube.com/playlist?list=bad!id",
		"https://www.youtube.com/playlist/extra?list=" + listID,
		"https://www.youtube.com/embed/videoseries",
		"https://www.youtube.com/clip/",
		"https://www.youtube.com/clip/bad!id",
		"https://www.youtube.com/post/" + postID + "/extra",
		"https://www.youtube.com/post/bad!id",
		"https://www.youtube.com/channel/" + channelID + "/community?lb=bad!id",
		"https://www.youtube.com/feed/subscriptions",
		"https://www.youtube.com/results?search_query=cats",
		"https://www.youtube.com/",
		"https://www.youtube.com",
	}
	for _, in := range tests {
		t.Run(in, func(t *testing.T) {
			got, err := Parse(in)
			if !errors.Is(err, domain.ErrUnsupportedURL) {
				t.Fatalf("Parse(%q) = %+v, %v; want ErrUnsupportedURL", in, got, err)
			}
		})
	}
}
