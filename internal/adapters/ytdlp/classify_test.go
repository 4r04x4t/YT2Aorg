package ytdlp

import (
	"errors"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

const loginHint = " Use --cookies-from-browser or --cookies for the authentication. See  https://github.com/yt-dlp/yt-dlp/wiki/FAQ#how-do-i-pass-cookies-to-yt-dlp  for how to manually pass cookies. Also see  https://github.com/yt-dlp/yt-dlp/wiki/Extractors#exporting-youtube-cookies  for tips on effectively exporting YouTube cookies"

// Samples are real yt-dlp messages, taken from yt-dlp's source
// (extractor/youtube/_video.py, extractor/common.py) and its issue tracker.
func TestClassify(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		want   error
	}{
		{"bot check curly apostrophe", "ERROR: [youtube] dQw4w9WgXcQ: Sign in to confirm you’re not a bot." + loginHint, domain.ErrBotCheck},
		{"bot check straight apostrophe", "ERROR: [youtube] dQw4w9WgXcQ: Sign in to confirm you're not a bot." + loginHint, domain.ErrBotCheck},
		{"rate limited try again later", "ERROR: [youtube] dQw4w9WgXcQ: Video unavailable. This content isn't available, try again later. The current session has been rate-limited by YouTube for up to an hour. It is recommended to use `-t sleep` to add a delay between video requests to avoid exceeding the rate limit.", domain.ErrBotCheck},
		{"http 429", "ERROR: [youtube] dQw4w9WgXcQ: Unable to download webpage: HTTP Error 429: Too Many Requests (caused by <HTTPError 429: Too Many Requests>)", domain.ErrBotCheck},
		{"http 403 on video data", "ERROR: unable to download video data: HTTP Error 403: Forbidden", domain.ErrBotCheck},
		{"http 403 on fragments then generic error", "[download] Got error: HTTP Error 403: Forbidden. Retrying fragment 1 (1/20)...\n[download] Got error: HTTP Error 403: Forbidden. Retrying fragment 1 (2/20)...\nERROR: fragment 1 not found, unable to continue", domain.ErrBotCheck},
		{"age sign in", "ERROR: [youtube] 07FYdnEawAQ: Sign in to confirm your age. This video may be inappropriate for some users." + loginHint, domain.ErrAgeRestricted},
		{"age restricted", "ERROR: [youtube] 07FYdnEawAQ: This video is age-restricted and only available on YouTube.", domain.ErrAgeRestricted},
		{"inappropriate", "ERROR: [youtube] x: This video may be inappropriate for some users.", domain.ErrAgeRestricted},
		{"members join", "ERROR: [youtube] Tq92D6wQ1mg: Join this channel to get access to members-only content like this video, and other exclusive perks.", domain.ErrMembersOnly},
		{"members level", "ERROR: [youtube] Tq92D6wQ1mg: This video is available to this channel's members on level: Tier 1 (or any higher level). Join this channel to get access to members-only content like this video, and other exclusive perks.", domain.ErrMembersOnly},
		{"music premium", "ERROR: [youtube] x: Video unavailable. This video is only available to Music Premium members", domain.ErrMembersOnly},
		{"subscriber only availability", "ERROR: [youtube] x: This video is subscriber_only", domain.ErrMembersOnly},
		{"requires payment", "ERROR: [youtube] x: This video requires payment to watch.", domain.ErrMembersOnly},
		{"video unavailable", "ERROR: [youtube] xxxxxxxxxxx: Video unavailable", domain.ErrUnavailable},
		{"private video", "ERROR: [youtube] yYr8q0y5Jfg: Private video. Sign in if you've been granted access to this video." + loginHint, domain.ErrPrivateContent},
		{"this video is unavailable", "ERROR: [youtube] BaW_jenozKc: This video is unavailable", domain.ErrUnavailable},
		{"this video is private", "ERROR: [youtube] abcdefghijk: This video is private", domain.ErrPrivateContent},
		{"private on another site", "ERROR: [vk] 1: Private video. Login if you have permissions to watch", domain.ErrPrivateContent},
		{"registered users", "ERROR: [vtm] x: This video is only available for registered users." + loginHint, domain.ErrLoginRequired},
		{"registered users of a site that sells access", "ERROR: [nebula] x: This video is only available for registered users." + loginHint, domain.ErrAccountsOnly},
		{"login required", "ERROR: [instagram] x: Login required to access this video", domain.ErrLoginRequired},
		{"a login hint alone tells nothing about who may see it", "ERROR: [x] y: Unable to extract title." + loginHint, domain.ErrAccountsOnly},
		{"login and subscription", "ERROR: [x] y: This video is only available for registered users with the appropriate subscription", domain.ErrMembersOnly},
		{"subscribers", "ERROR: [twitch] v1: This VOD is for subscribers only", domain.ErrMembersOnly},
		{"another site's members", "ERROR: [nebula] x: This video/podcast is for members only", domain.ErrMembersOnly},
		{"a page called login required", "ERROR: [generic] login required: Unable to download webpage (caused by timeout)", nil},
		{"terminated account", "ERROR: [youtube] abcdefghijk: This video is no longer available because the YouTube account associated with this video has been terminated.", domain.ErrUnavailable},
		{"removed by uploader", "ERROR: [youtube] x: Video unavailable. This video has been removed by the uploader", domain.ErrUnavailable},
		{"terms of service", "ERROR: [youtube] x: This video has been removed for violating YouTube's Terms of Service", domain.ErrUnavailable},
		{"geo not made available", "ERROR: [youtube] x: The uploader has not made this video available in your country", domain.ErrUnavailable},
		{"geo not available", "ERROR: [youtube] x: Video unavailable. This video is not available in your country", domain.ErrUnavailable},
		{"geo restriction", "ERROR: [vimeo] 1: This video is not available from your location due to geo restriction", domain.ErrUnavailable},
		{"upcoming live", "ERROR: [youtube] x: This live event will begin in 3 hours.", domain.ErrUnavailable},
		{"premiere", "ERROR: [youtube] x: Premieres in 10 hours", domain.ErrUnavailable},
		{"ended stream without a recording", "ERROR: [youtube] x: This live stream recording is not available.", domain.ErrUnavailable},
		{"ended live event", "ERROR: [youtube] x: This live event has ended.", domain.ErrUnavailable},
		{"terminated account", "ERROR: [youtube] x: Video unavailable. This video is no longer available because the YouTube account associated with this video has been terminated.", domain.ErrUnavailable},
		{"unsupported url", "ERROR: Unsupported URL: https://example.com/nothing", domain.ErrUnsupportedURL},
		{"not a valid url", "ERROR: 'foo' is not a valid URL. Set --default-search \"ytsearch\" (or run  yt-dlp \"ytsearch:foo\" ) to search YouTube", domain.ErrUnsupportedURL},
		{"unsupported url containing premium", "ERROR: Unsupported URL: https://example.com/premium/video", domain.ErrUnsupportedURL},
		{"unsupported url containing age-restricted", "ERROR: Unsupported URL: https://example.com/watch/age-restricted-clip", domain.ErrUnsupportedURL},
		{"unsupported url containing try again later", "ERROR: Unsupported URL: https://example.com/try%20again%20later/members-only", domain.ErrUnsupportedURL},
		{"url in other error does not classify", "ERROR: [generic] Unable to download webpage http://example.com/members-only/premium (caused by timeout)", nil},
		{"warning without error line does not classify", "WARNING: [youtube:tab] premium-only playlists exist\nTraceback (most recent call last):\nKeyError: 'x'", nil},
		{"bot warning without error line still classifies", "WARNING: [youtube] HTTP Error 429: Too Many Requests\nTraceback (most recent call last):\nKeyError: 'x'", domain.ErrBotCheck},
		{"crash text without error line classifies", "Traceback (most recent call last):\nyt_dlp.utils.DownloadError: Video unavailable", domain.ErrUnavailable},
		{"uppercase still matches", "ERROR: VIDEO UNAVAILABLE", domain.ErrUnavailable},
		{"channel without a shorts tab", "ERROR: [youtube:tab] @chan: This channel does not have a shorts tab", domain.ErrSectionMissing},
		{"channel without a live tab", "ERROR: [youtube:tab] UCEH7P7kyJIkS_gJf93VYbmg: This channel does not have a streams tab", domain.ErrSectionMissing},
		{"missing tab wins over a handle that matches a rule", "ERROR: [youtube:tab] @PremiumCars: This channel does not have a shorts tab", domain.ErrSectionMissing},
		{"captcha", "ERROR: [youtube] dQw4w9WgXcQ: Video unavailable. YouTube is requiring a captcha challenge before playback", domain.ErrBotCheck},
		{"captcha with another reason", "ERROR: [youtube] dQw4w9WgXcQ: This content isn’t available. YouTube is requiring a captcha challenge before playback", domain.ErrBotCheck},
		{"ip block", "ERROR: [youtube] dQw4w9WgXcQ: All player responses are invalid. Your IP is likely being blocked by Youtube", domain.ErrBotCheck},
		{"captcha in an id is not a bot check", "ERROR: [generic] captcha-challenge: Unable to download webpage: HTTP Error 500: Internal Server Error", nil},
		{"bot check in cp1252", "ERROR: [youtube] dQw4w9WgXcQ: Sign in to confirm you\x92re not a bot." + loginHint, domain.ErrBotCheck},
		{"bot check in cp932", "ERROR: [youtube] dQw4w9WgXcQ: Sign in to confirm you\x81\x66re not a bot." + loginHint, domain.ErrBotCheck},
		{"bot check without the apostrophe", "ERROR: [youtube] dQw4w9WgXcQ: Sign in to confirm youre not a bot." + loginHint, domain.ErrBotCheck},
		{"premium in a page name", "ERROR: [generic] premium-show: Unable to download webpage: HTTP Error 500: Internal Server Error (caused by <HTTPError 500: Internal Server Error>)", nil},
		{"premium in a page name with spaces", "ERROR: [generic] my premium show: Unable to download webpage: HTTP Error 500: Internal Server Error", nil},
		{"premium in a handle", "ERROR: [youtube:tab] @PremiumCars: Unable to download API page: HTTP Error 500: Internal Server Error", nil},
		{"age-restricted in a page name", "ERROR: [vimeo] age-restricted: Unable to download webpage: HTTP Error 500", nil},
		{"premium in the message still counts", "ERROR: [tennistv] final: This is possibly a premium video", domain.ErrMembersOnly},
		{"premium in a message without an id", "ERROR: [radiocanada] Disponible seulement en premium", domain.ErrMembersOnly},
		{"generic page forbidden", "ERROR: [generic] some page: Unable to download webpage: HTTP Error 403: Forbidden", domain.ErrBotCheck},
		{"thumbnail 403 does not explain a 404", "WARNING: Unable to download video thumbnail 0: HTTP Error 403: Forbidden\nERROR: unable to download video data: HTTP Error 404: Not Found", nil},
		{"subtitle 429 does not explain a 404", "WARNING: Unable to download video subtitles for 'en': HTTP Error 429: Too Many Requests\nERROR: unable to download video data: HTTP Error 404: Not Found", nil},
		{"other 429 warning still explains a failure", "WARNING: [youtube] Unable to download API page: HTTP Error 429: Too Many Requests\nERROR: [youtube] dQw4w9WgXcQ: Failed to extract any player response", domain.ErrBotCheck},
		{"site does not answer", "ERROR: [youtube:tab] @chan: Unable to download webpage: The read operation timed out (caused by TransportError('The read operation timed out'))", domain.ErrSiteUnreachable},
		{"connection timed out", "ERROR: [youtube] dQw4w9WgXcQ: Unable to download API page: HTTPSConnection(host='www.youtube.com', port=443): Failed to establish a new connection: [Errno 110] Connection timed out", domain.ErrSiteUnreachable},
		{"name not found", "ERROR: [generic] Unable to download webpage: Failed to resolve 'nowhere.example' ([Errno -2] Name or service not known)", domain.ErrSiteUnreachable},
		{"no network on Windows", "ERROR: [generic] x: Unable to download webpage: <urlopen error [Errno 11001] getaddrinfo failed>", domain.ErrSiteUnreachable},
		{"a removed video explains more than a timeout", "WARNING: [youtube] Unable to download API page: timed out\nERROR: [youtube] x: Video unavailable", domain.ErrUnavailable},
		{"unknown", "ERROR: something else broke", nil},
		{"empty", "", nil},
		{"premium warning does not classify", "WARNING: [youtube:tab] members-only or premium-only playlists/tabs exist\nERROR: postprocessing: Conversion failed!", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.stderr)
			if !errors.Is(got, tt.want) || (tt.want == nil && got != nil) {
				t.Errorf("Classify() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestErrorMessage(t *testing.T) {
	tests := []struct {
		name string
		err  *Error
		want []string
	}{
		{
			name: "classified",
			err:  &Error{Kind: domain.ErrBotCheck, Message: "Sign in", ExitCode: 1},
			want: []string{"yt-dlp", domain.ErrBotCheck.Error(), "Sign in"},
		},
		{
			name: "unclassified",
			err:  &Error{Message: "boom", ExitCode: 2},
			want: []string{"yt-dlp", "status 2", "boom"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.err.Error()
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("Error() = %q, missing %q", got, w)
				}
			}
			if errors.Unwrap(tt.err) != tt.err.Kind {
				t.Errorf("Unwrap() = %v, want %v", errors.Unwrap(tt.err), tt.err.Kind)
			}
		})
	}
}

func TestMessage(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		want   string
	}{
		{"error lines win", "WARNING: a\nERROR: first\nnoise\nERROR: second\n", "first\nsecond"},
		{"falls back to last lines", "line1\nline2\nline3\nline4\nline5\n\n", "line3\nline4\nline5"},
		{"strips ansi", "ERROR: \x1b[0;31mred\x1b[0m text", "red text"},
		{"empty", "  \n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := message(tt.stderr, redactor{}); got != tt.want {
				t.Errorf("message() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMessageTruncates(t *testing.T) {
	got := message("ERROR: "+strings.Repeat("x", 5000), redactor{})
	if len(got) > maxMessage+len("…") {
		t.Errorf("len = %d, want <= %d", len(got), maxMessage)
	}
}

func TestRedact(t *testing.T) {
	opts := domain.FetchOptions{Proxy: "socks5://alice:s3cr%40t@proxy.example:1080", CookiesFile: "/home/u/cookies.txt"}
	r := newRedactor(opts)
	in := "ERROR: Unable to connect to proxy socks5://alice:s3cr%40t@proxy.example:1080 (user alice, pass s3cr@t)\nCookie: SID=abc; HSID=def\nset-cookie: x=y"
	got := r.redact(in)
	for _, secret := range []string{"alice", "s3cr", "SID=abc", "x=y"} {
		if strings.Contains(got, secret) {
			t.Errorf("redact() = %q, still contains %q", got, secret)
		}
	}
	if !strings.Contains(got, "****") {
		t.Errorf("redact() = %q, want **** marker", got)
	}
	if !strings.Contains(got, "proxy.example:1080") {
		t.Errorf("redact() = %q, want host kept", got)
	}
}

func TestRedactNoSecrets(t *testing.T) {
	tests := []domain.FetchOptions{
		{},
		{Proxy: "http://proxy.example:8080"},
		{Proxy: "::not a url::"},
	}
	for _, opts := range tests {
		r := newRedactor(opts)
		if got := r.redact("plain text"); got != "plain text" {
			t.Errorf("redact(%+v) = %q", opts, got)
		}
	}
}

func TestPiecesLost(t *testing.T) {
	const (
		gaveUp403 = "ERROR: \r[download] Got error: HTTP Error 403: Forbidden. Giving up after 20 retries\n"
		gaveUp404 = "ERROR: \r[download] Got error: HTTP Error 404: Not Found. Giving up after 20 retries\n"
	)
	tests := []struct {
		name   string
		stderr string
		want   pieceLoss
	}{
		{"forbidden fragment", gaveUp403 + "ERROR: fragment 3 not found, unable to continue\n", piecesGone},
		{"gone fragment with a warning", "WARNING: [generic] Falling back\n" + gaveUp404 + "ERROR: fragment 7 not found, unable to continue\n", piecesGone},
		{"concurrent fragments", gaveUp403 + gaveUp403 + "ERROR: write to closed file\n", piecesGone},
		{"rate limit", "ERROR: \r[download] Got error: HTTP Error 429: Too Many Requests. Giving up after 20 retries\nERROR: fragment 3 not found, unable to continue\n", piecesLimited},
		{"rate limit next to a gone fragment", "ERROR: \r[download] Got error: HTTP Error 429: Too Many Requests\n" + gaveUp404, piecesLimited},
		{"another error as well", gaveUp404 + "ERROR: Postprocessing: Conversion failed!\n", otherFailure},
		{"whole file forbidden", "ERROR: unable to download video data: HTTP Error 403: Forbidden\n", otherFailure},
		{"warnings only", "WARNING: fragment 3 not found, unable to continue\n", otherFailure},
		{"empty", "", otherFailure},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := piecesLost(tt.stderr); got != tt.want {
				t.Errorf("piecesLost() = %v, want %v", got, tt.want)
			}
		})
	}
}
