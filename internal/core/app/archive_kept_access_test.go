package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// broadcastBench is an accessBench with a job for a past broadcast on Twitch. Of a
// closed one, the resolver tells that it is for subscribers.
type broadcastBench struct {
	*accessBench
	folder *shakyFolder
	chats  []ports.ChatReplayRequest
}

// shakyFolder is a private folder that cannot be written while fail is set.
type shakyFolder struct {
	ports.PrivateStore
	fail error
}

func (f *shakyFolder) Keep(ctx context.Context, item domain.KeptItem) error {
	if f.fail != nil {
		return f.fail
	}
	return f.PrivateStore.Keep(ctx, item)
}

// Comments and ChatReplay implement ports.ExtrasFetcher.
func (b *broadcastBench) Comments(context.Context, ports.CommentsRequest) (string, error) {
	return "", errors.New("not wanted")
}

func (b *broadcastBench) ChatReplay(_ context.Context, request ports.ChatReplayRequest) (string, error) {
	b.chats = append(b.chats, request)
	path := filepath.Join(request.Dir, "chat.jsonl")
	return path, os.WriteFile(path, []byte(twitchEvent), 0o600)
}

// realNames gives items the names that archive.org and the private folder accept.
type realNames struct{ fakeItems }

func (n realNames) Identifier(info domain.Info) string {
	return strings.ReplaceAll(n.fakeItems.Identifier(info), ":", "-")
}

func newBroadcastBench(t *testing.T, availability string) *broadcastBench {
	t.Helper()
	b := &broadcastBench{accessBench: newAccessBench(t, "", 0)}
	b.folder = &shakyFolder{PrivateStore: b.accessBench.folder}
	b.runner.Private, b.runner.Extras, b.runner.Items = b.folder, &ExtrasPipeline{Fetcher: b}, realNames{}
	b.login("subscriber", 7, func(n *access.NewSession) {
		n.Site, n.Member = "twitch.tv", true
		n.Cookies = []byte("# Netscape HTTP Cookie File\n.twitch.tv\tTRUE\t/\tTRUE\t0\tauth-token\tsecret\n")
	})
	b.tells(availability)
	job := b.job
	if err := b.store.Cancel(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	b.job = mustDispatchEnqueue(t, b.store, domain.Job{
		URL: broadcastURL(1), UserID: 7, Options: domain.JobOptions{Collection: "c", Chat: domain.ChatMessages},
	})
	return b
}

// tells sets what the site says about the video from now on.
func (b *broadcastBench) tells(availability string) {
	info := pastBroadcast(1, twitchStreamID, b.now.Add(-24*time.Hour))
	info.UploaderID, info.Availability = watchedLogin, availability
	b.resolver.infos[broadcastURL(1)], b.downloader.infos[broadcastURL(1)] = info, info
	if availability != "public" {
		b.refuses(domain.ErrMembersOnly)
	}
}

// refuses makes the site refuse everybody without a login.
func (b *broadcastBench) refuses(err error) {
	b.site.refuses[""], b.site.downloadRefuses[""] = err, err
}

// deletes makes the site forget the video.
func (b *broadcastBench) deletes() {
	b.refuses(domain.ErrUnavailable)
	b.site.refuses["subscriber"], b.site.downloadRefuses["subscriber"] = domain.ErrUnavailable, domain.ErrUnavailable
}

func (b *broadcastBench) chooses(mode domain.MembersMode) {
	b.t.Helper()
	target, err := access.ParseTarget(watchedTwitch)
	if err != nil {
		b.t.Fatal(err)
	}
	if mode == domain.MembersPublish {
		_, err = b.choices.Publish(b.t.Context(), b.admin(), target, "en", b.choices.Statement("en", target))
	} else {
		err = b.choices.Choose(b.t.Context(), b.admin(), target, mode)
	}
	if err != nil {
		b.t.Fatal(err)
	}
}

// again runs the next attempt, which must not ask the site for the video.
func (b *broadcastBench) again() domain.Job {
	b.t.Helper()
	b.site.takeAsked()
	b.now = b.now.Add(time.Hour)
	job := b.run()
	if asked := b.site.takeAsked(); asked != "" {
		b.t.Errorf("the site was asked %q", asked)
	}
	return job
}

func (b *broadcastBench) wantNothingLeft() {
	b.t.Helper()
	if left, _ := os.ReadDir(b.runner.WorkDir); len(left) > 0 {
		b.t.Errorf("on the disk: %v", left)
	}
}

// What an earlier attempt has downloaded is judged again before it goes anywhere, and
// the site is not asked. What everybody could see may be published, whatever the site
// has done since; what was closed goes where the choices of this moment send it.
func TestKeptDownloadIsJudgedAgain(t *testing.T) {
	down, full := errors.New("archive.org is down"), errors.New("no space left on device")
	t.Run("public, then deleted", func(t *testing.T) {
		b := newBroadcastBench(t, "public")
		b.archive.uploadErr = down
		b.want(b.run(), domain.JobQueued, "unknown", 0)
		b.archive.uploadErr = nil
		b.deletes()
		b.want(b.again(), domain.JobDone, "", 1)
		b.wantNothingLeft()
	})
	t.Run("public, then closed", func(t *testing.T) {
		b := newBroadcastBench(t, "public")
		b.archive.uploadErr = down
		b.want(b.run(), domain.JobQueued, "unknown", 0)
		b.archive.uploadErr = nil
		b.tells("subscriber_only")
		b.want(b.again(), domain.JobDone, "", 1)
	})
	t.Run("closed and kept, then deleted", func(t *testing.T) {
		b := newBroadcastBench(t, "subscriber_only")
		b.chooses(domain.MembersKeepPrivate)
		b.folder.fail = full
		b.want(b.run(), domain.JobQueued, "unknown", 0)
		b.folder.fail = nil
		b.deletes()
		b.want(b.again(), domain.JobSkipped, "kept_private", 0)
		b.wantNothingLeft()
		if len(b.chats) != 2 || !b.chats[0].Closed || !b.chats[1].Closed || b.chats[0].Fetch.Session.IsZero() ||
			b.chats[1].Fetch.Session != b.chats[0].Fetch.Session {
			t.Errorf("the chat was asked for with %+v", b.chats)
		}
	})
	t.Run("closed and confirmed, then withdrawn", func(t *testing.T) {
		b := newBroadcastBench(t, "subscriber_only")
		b.chooses(domain.MembersPublish)
		b.archive.uploadErr = down
		b.want(b.run(), domain.JobQueued, "unknown", 0)
		b.archive.uploadErr = nil
		b.deletes()
		b.chooses(domain.MembersKeepPrivate)
		b.want(b.again(), domain.JobSkipped, "kept_private", 0)
	})
	t.Run("closed and kept, then not wanted", func(t *testing.T) {
		b := newBroadcastBench(t, "subscriber_only")
		b.chooses(domain.MembersKeepPrivate)
		b.folder.fail = full
		b.want(b.run(), domain.JobQueued, "unknown", 0)
		b.folder.fail = nil
		b.chooses(domain.MembersSkip)
		b.want(b.again(), domain.JobSkipped, "members_only", 0)
		b.wantNothingLeft()
	})
}

// The note of the download is enough to know that a video was closed: the metadata may
// not say it, and a server that was killed has not stored what the job had learned.
func TestNoteOfADownloadSaysForWhomItWas(t *testing.T) {
	b := newBroadcastBench(t, "")
	b.chooses(domain.MembersKeepPrivate)
	b.folder.fail = errors.New("no space left on device")
	b.want(b.run(), domain.JobQueued, "unknown", 0)
	b.folder.fail = nil
	b.deletes()
	dir := filepath.Join(b.runner.WorkDir, keptPrefix+b.job.ID)
	kept, err := readKept(dir)
	if err != nil || kept.files.Info.Availability != "subscriber_only" {
		t.Fatalf("kept %+v, %v", kept, err)
	}
	options := Options{KeepAs: b.job.ID, Collection: "c", Visit: b.guard.Visit(access.Visitor{Owner: domain.OwnerOf(7)})}
	report, err := b.runner.ArchiveMany(t.Context(), []string{broadcastURL(1)}, options)
	if err != nil || len(report.Results) != 1 || !errors.Is(report.Results[0].Err, domain.ErrKeptPrivate) || len(b.archive.uploaded) > 0 {
		t.Errorf("report %+v, %v", report, err)
	}
}

// A login that is used for a public video, for example after a bot check, does not
// open the chat of it.
func TestChatOfAPublicVideoIsAskedForWithoutLeave(t *testing.T) {
	b := newBroadcastBench(t, "public")
	b.refuses(domain.ErrBotCheck)
	b.want(b.run(), domain.JobDone, "", 1)
	if len(b.chats) != 1 || b.chats[0].Closed {
		t.Errorf("the chat was asked for with %+v", b.chats)
	}
}
