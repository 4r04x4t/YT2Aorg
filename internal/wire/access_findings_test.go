package wire

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/cli"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// script replaces the fake yt-dlp. @LOG@ is the file for its arguments.
func (s *membersServer) script(body string) {
	s.t.Helper()
	body = strings.ReplaceAll(body, "@LOG@", s.calls)
	if err := os.WriteFile(filepath.Join(s.w.tools(s.paths).BinDir(), "yt-dlp"), []byte(body), 0o700); err != nil { //nolint:gosec // G306: test executable
		s.t.Fatal(err)
	}
}

// serve runs the whole server until a job of the Telegram user 42 is in a state that
// enough accepts.
func (s *membersServer) serve(link string, enough func(domain.Job) bool) domain.Job {
	s.t.Helper()
	components, closer, err := s.w.buildDefaultServer(s.t.Context(), s.cfg, s.paths, slog.New(slog.NewTextHandler(s, nil)))
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = closer.Close() }()
	store, err := s.w.openJobs(s.t.Context(), s.cfg, s.paths)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	job, err := store.Enqueue(s.t.Context(), domain.Job{URL: link, UserID: 42})
	if err != nil {
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(s.t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- components[0](ctx) }()
	waitUntil(ctx, s.t, done, func() bool {
		job, err = store.Get(ctx, job.ID)
		return err == nil && enough(job)
	})
	cancel()
	if err := <-done; err != nil {
		s.t.Error(err)
	}
	return job
}

func ended(job domain.Job) bool {
	return job.State != domain.JobQueued && job.State != domain.JobLeased && job.State != domain.JobDownloading &&
		job.State != domain.JobUploading && job.State != domain.JobVerifying
}

func (s *membersServer) add(service *cli.Access, session access.NewSession) {
	s.t.Helper()
	if _, err := service.Sessions.Add(s.t.Context(), domain.OwnerOf(42), session); err != nil {
		s.t.Fatal(err)
	}
}

// subscribersYtDlp repeats what yt-dlp 2026.12.12 says about a recording on
// Twitch for subscribers: the refusal, and with the cookies of a subscriber
// metadata without a word about who may see it.
const subscribersYtDlp = `#!/bin/sh
printf '%s\n' "$*" >> '@LOG@'
cookies= dir= download=
while [ $# -gt 0 ]; do
	case $1 in
	--cookies) cookies=$2; shift ;;
	-P) dir=$2; shift ;;
	--write-info-json) download=1 ;;
	esac
	shift
done
if [ -z "$cookies" ]; then
	echo 'ERROR: [twitch:vod] 1234567890: You must be logged into an account that has access to this subscriber-only content. Use --cookies, --cookies-from-browser, --username and --password, --netrc-cmd, or --netrc (twitch) to provide account credentials. See  https://github.com/yt-dlp/yt-dlp/wiki/FAQ#how-do-i-pass-cookies-to-yt-dlp  for how to manually pass cookies' >&2
	exit 1
fi
info='{"id":"v1234567890","extractor":"twitch:vod","extractor_key":"TwitchVod","webpage_url":"https://www.twitch.tv/videos/1234567890","title":"Subscribers only","uploader":"Chan","uploader_id":"chan","live_status":"was_live","was_live":true,"filesize_approx":5}'
if [ -n "$download" ]; then
	printf '%s' "$info" > "$dir/v1234567890.info.json"
	printf 'media' > "$dir/v1234567890.mp4"
	echo 'yt2aorg-selected "v1234567890.mp4" null'
	echo "yt2aorg-finished \"$dir/v1234567890.mp4\""
else
	printf '%s\n' "$info"
fi
`

func TestServerDoesNotPublishRecordingsForSubscribers(t *testing.T) {
	const recording = "https://www.twitch.tv/videos/1234567890"
	login := access.NewSession{Site: "twitch.tv", Cookies: []byte("# Netscape HTTP Cookie File\n.twitch.tv\tTRUE\t/\tTRUE\t0\tauth-token\t" + loginMarker + "\n")}
	subscriber := login
	subscriber.Member = true
	keep := access.Target{Site: "twitch.tv", Channel: "chan"}
	for _, tt := range []struct {
		name    string
		login   access.NewSession
		cookies bool // in config.yaml
		keep    bool
		kind    string
	}{
		{"login, nothing chosen", login, false, false, "members_only"},
		{"login of a subscriber, nothing chosen", subscriber, false, false, "members_only"},
		{"kept", subscriber, false, true, "kept_private"},
		{"cookies in config.yaml, nothing chosen", login, true, false, "members_only"},
		{"cookies in config.yaml, kept", login, true, true, "kept_private"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newMembersServer(t)
			s.script(subscribersYtDlp)
			service := s.access()
			if tt.cookies {
				path := filepath.Join(t.TempDir(), "cookies.txt")
				if err := os.WriteFile(path, tt.login.Cookies, 0o600); err != nil {
					t.Fatal(err)
				}
				s.cfg.Cookies = path
			} else {
				s.add(service, tt.login)
			}
			if tt.keep {
				if err := service.Choices.Choose(t.Context(), service.Actor, keep, domain.MembersKeepPrivate); err != nil {
					t.Fatal(err)
				}
			}
			job := s.serve(recording, ended)
			if job.State != domain.JobSkipped || job.ErrorKind != tt.kind || len(s.puts) != 0 {
				t.Errorf("job %s (%s: %s), sent to archive.org: %v", job.State, job.ErrorKind, job.ErrorMessage, s.puts)
			}
			kept, err := service.Kept.List(t.Context(), service.Actor)
			if err != nil || (len(kept) == 1) != tt.keep {
				t.Errorf("kept %+v, %v", kept, err)
			}
			if tt.keep && len(kept) == 1 && kept[0].ChannelID != "chan" {
				t.Errorf("the kept item does not know its channel: %+v", kept[0])
			}
		})
	}
}

// TestLoginOfAKilledServerIsDeleted: the next start removes it, also when no job
// needs a login, and so does the removal of the session.
func TestLoginOfAKilledServerIsDeleted(t *testing.T) {
	s := newMembersServer(t)
	s.script("#!/bin/sh\necho 'ERROR: [youtube] aaaaaaaaaaa: Video unavailable' >&2\nexit 1\n")
	service := s.access()
	added := s.login(service, 42)
	left := filepath.Join(s.paths.Work, "yt2aorg-login-123", "cookies.txt")
	leave := func() {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(left), 0o700); err != nil {
			t.Fatal(err)
		}
		for path, content := range map[string]string{left: loginFile, filepath.Join(filepath.Dir(left), ".lock"): ""} {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	gone := func(when string) {
		t.Helper()
		if _, err := os.Stat(filepath.Dir(left)); err == nil {
			t.Errorf("%s the login is still on the disk in the clear", when)
		}
	}
	leave()
	s.serve(memberVideo, func(domain.Job) bool { return true })
	gone("after a restart")
	leave()
	if _, err := service.Sessions.Remove(t.Context(), domain.OwnerOf(42), added.Session.ID); err != nil {
		t.Fatal(err)
	}
	gone("after the session was removed")
	leave()
	s.access()
	gone("after another command")
}

const ageYtDlp = `#!/bin/sh
printf '%s\n' "$*" >> '@LOG@'
case "$*" in *--cookies*) echo '{"id":"aaaaaaaaaaa","extractor":"youtube","webpage_url":"https://www.youtube.com/watch?v=aaaaaaaaaaa","title":"Film","channel_id":"UCaaaaaaaaaaaaaaaaaaaaaa","availability":"needs_auth","age_limit":18,"live_status":"is_live"}'; exit 0 ;; esac
echo 'ERROR: [youtube] aaaaaaaaaaa: Sign in to confirm your age. This video may be inappropriate for some users.' >&2
exit 1
`

func TestReplacedSecretKey(t *testing.T) {
	s := newMembersServer(t)
	s.script(ageYtDlp)
	login := access.NewSession{Site: "youtube.com", Name: "old", AgeVerified: true, Cookies: []byte(loginFile)}
	s.add(s.access(), login)
	if err := os.WriteFile(s.paths.SecretKeyFile(), []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := s.serve(memberVideo, ended)
	if job.State != domain.JobNeedsSession || job.ErrorKind != "session_unreadable" || !strings.Contains(job.ErrorMessage, "secret key") {
		t.Errorf("job %s (%s: %s)", job.State, job.ErrorKind, job.ErrorMessage)
	}
	// A login that was saved with the new key works next to the old one.
	login.Name = "new"
	s.add(s.access(), login)
	job = s.serve(memberVideo, func(job domain.Job) bool { return job.ErrorKind != "" })
	if job.ErrorKind != "live_not_finished" {
		t.Errorf("job %s (%s: %s), want the answer that the site gives to the new login", job.State, job.ErrorKind, job.ErrorMessage)
	}
}
