package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	cookieMarker = "s3cr3t-c00kie-value"
	loginCookies = "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t1893456000\tLOGIN_INFO\t" + cookieMarker + "\n" +
		".youtube.com\tTRUE\t/\tTRUE\t1893456000\tSAPISID\t" + cookieMarker + "\n.bank.example\tTRUE\t/\tTRUE\t0\tauth\tbank-secret\n"
	testChannel = "UCaaaaaaaaaaaaaaaaaaaaaa"
)

type openBox struct{}

func (openBox) Seal(plain []byte) (string, error)  { return string(plain), nil }
func (openBox) Open(sealed string) ([]byte, error) { return []byte(sealed), nil }

// deletingClient also deletes messages, as Telegram does.
type deletingClient struct {
	*fakeTelegramClient
	deleted   []int64
	deleteErr error
}

func (c *deletingClient) Delete(_ context.Context, _, messageID int64) error {
	c.deleted = append(c.deleted, messageID)
	return c.deleteErr
}

func newSessionBot(t *testing.T) (*Bot, *deletingClient, *sqlstore.Store) {
	t.Helper()
	bot, fake, jobs := newTestBot(t)
	store, ok := jobs.(*sqlstore.Store)
	if !ok {
		t.Fatalf("store = %T", jobs)
	}
	client := &deletingClient{fakeTelegramClient: fake}
	bot.client = client
	bot.logins = &access.Sessions{Store: store, Box: openBox{}, Waiters: store}
	bot.intake.Access = &access.Guard{Sessions: store, Rules: store}
	return bot, client, store
}

// document sends a file with a caption as user 2, who is no administrator.
func document(t *testing.T, bot *Bot, client *deletingClient, name, caption, content string) string {
	t.Helper()
	client.download = []byte(content)
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{
		UserID: 2, ChatID: 2, MessageID: 77, LanguageCode: "en", Text: caption,
		Document: &ports.TelegramDocument{ID: "f", Name: name, Size: int64(len(content))},
	}); err != nil {
		t.Fatal(err)
	}
	return client.sent[len(client.sent)-1].message.Text
}

func englishUser(bot *Bot) {
	bot.languages[2] = "en"
}

func TestSessionByDocument(t *testing.T) {
	bot, client, store := newSessionBot(t)
	englishUser(bot)
	job := finishJob(t, store, domain.Job{URL: videoURL, UserID: 2}, domain.JobNeedsSession, "session_age")

	text := document(t, bot, client, "cookies.txt", "/sessions add youtube.com age member "+testChannel+" name=second", loginCookies)
	wantText(t, text, "“second” for youtube.com is saved", "2030-01-01", "other websites in the file: 1", "start again now: 1",
		"separate account", "I have deleted your message")
	if len(client.deleted) != 1 || client.deleted[0] != 77 {
		t.Errorf("deleted messages %v", client.deleted)
	}
	sessions, err := store.ListSessions(t.Context(), domain.OwnerOf(2))
	if err != nil || len(sessions) != 1 || !sessions[0].AgeVerified || !sessions[0].Member || sessions[0].Channels[0] != testChannel {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	if queued, err := store.Get(t.Context(), job.ID); err != nil || queued.State != domain.JobQueued {
		t.Errorf("job = %+v, %v", queued, err)
	}

	send(t, bot, 2, "/sessions")
	wantText(t, client.sent[len(client.sent)-1].message.Text, "second (youtube.com), age-verified, member, only for "+testChannel, "no known problem", "ends 2030-01-01", "/sessions add")
	send(t, bot, 1, "/sessions") // the administrator does not see it
	rejectText(t, client.sent[len(client.sent)-1].message.Text, "second (", testChannel)
	send(t, bot, 1, "/sessions remove second")
	wantText(t, client.sent[len(client.sent)-1].message.Text, "no such login session")
	send(t, bot, 2, "/sessions check second")
	wantText(t, client.sent[len(client.sent)-1].message.Text, "“second”: no known problem", "only at the saved copy")
	send(t, bot, 2, "/sessions remove second")
	wantText(t, client.sent[len(client.sent)-1].message.Text, "“second” for youtube.com is deleted")
	if left, _ := store.ListSessions(t.Context(), domain.OwnerOf(2)); len(left) != 0 {
		t.Errorf("left: %+v", left)
	}
	for _, sent := range client.sent {
		if strings.Contains(sent.message.Text, cookieMarker) || strings.Contains(sent.message.Text, "bank") {
			t.Errorf("a message repeats the login: %s", sent.message.Text)
		}
	}
}

func TestTheMessageWithALoginIsAlwaysDeleted(t *testing.T) {
	for _, tt := range []struct {
		name, file, caption, content string
		deleteErr                    error
		want                         []string
	}{
		{"no login in it", "cookies.txt", "/sessions add youtube.com", "SID=" + cookieMarker, nil, []string{"Line 1 is not from", "I have deleted"}},
		{"wrong site", "cookies.txt", "/sessions add vimeo.com", loginCookies, nil, []string{"no cookies of this website", "I have deleted"}},
		{"caption without a site", "cookies.txt", "/sessions add", loginCookies, nil, []string{"as its caption", "I have deleted"}},
		{"another kind of file", "cookies.zip", "/sessions add youtube.com", loginCookies, nil, []string{"as a file", "I have deleted"}},
		{"too large", "cookies.txt", "/sessions add youtube.com", strings.Repeat("#", maxTelegramDocumentBytes+1), nil, []string{"too large", "I have deleted"}},
		{"sent like a list of links", "cookies.txt", "", loginCookies, nil, []string{"is the login to a website", "not used or saved", "I have deleted"}},
		{"Telegram keeps the message", "cookies.txt", "/sessions add youtube.com", loginCookies, errors.New("too old"), []string{"is saved", "Please delete it yourself"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bot, client, _ := newSessionBot(t)
			englishUser(bot)
			client.deleteErr = tt.deleteErr
			text := document(t, bot, client, tt.file, tt.caption, tt.content)
			wantText(t, text, tt.want...)
			if len(client.deleted) != 1 || strings.Contains(text, cookieMarker) {
				t.Errorf("deleted %v, answered %s", client.deleted, text)
			}
		})
	}
}

// TestALoginNeverStaysInTheChat: whatever is wrong with the caption or the file,
// the message is deleted, or the user is told that they have to do it.
func TestALoginNeverStaysInTheChat(t *testing.T) {
	const spaces = ".youtube.com TRUE / TRUE 1893456000 LOGIN_INFO " + cookieMarker
	big := loginCookies + strings.Repeat("# filler\n", 130000)
	stray, maybe := "I have not used or saved it", "If the file holds a login, please delete your message"
	for _, tt := range []struct {
		name, file, caption, content string
		deleted                      bool
		want                         string
	}{
		{"command in the singular", "cookies.txt", "/session add youtube.com age", loginCookies, true, stray},
		{"another command", "cookies.txt", "/login youtube.com", loginCookies, true, stray},
		{"/start", "cookies.txt", "/start", loginCookies, true, stray},
		{"/channels", "cookies.txt", "/channels", loginCookies, true, stray},
		{"JSON", "cookies.json", "", `[{"domain":".youtube.com","name":"LOGIN_INFO","value":"` + cookieMarker + `"}]`, true, stray},
		{"JSON in an object", "export.json", "/sessions_add", `{"url":"https://www.youtube.com","cookies":[{"domain":".youtube.com","name":"a","value":"` + cookieMarker + `"}]}`, true, stray},
		{"no extension", "www.youtube.com_cookies", "", loginCookies, true, stray},
		{"unsuspicious name", "notes.md", "", loginCookies, true, stray},
		{"tabs became spaces", "notes.txt", "", spaces, true, stray},
		{"whole browser", "cookies.txt", "", big, true, "too large"},
		{"whole browser under another name", "export.txt", "", big, false, maybe},
		{"packed", "cookies.zip", "", "PK\x03\x04", true, "Only .txt documents"},
		{"packed under another name", "export.zip", "", "PK\x03\x04", false, maybe},
		{"header", "text.txt", "", "SID=" + cookieMarker + "; HSID=x", true, stray},
		{"unknown text", "my cookies.txt", "", "token " + cookieMarker, true, "contains no links"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bot, client, store := newSessionBot(t)
			englishUser(bot)
			text := document(t, bot, client, tt.file, tt.caption, tt.content)
			wantText(t, text, tt.want)
			if deleted := len(client.deleted) == 1; deleted != tt.deleted {
				t.Errorf("deleted: %t, want %t; answer: %s", deleted, tt.deleted, text)
			}
			if tt.deleted {
				wantText(t, text, "I have deleted your message", "/sessions add youtube.com")
			}
			if sessions, err := store.ListSessions(t.Context(), domain.OwnerOf(2)); err != nil || len(sessions) != 0 || strings.Contains(text, cookieMarker) {
				t.Errorf("saved %v or repeated it: %s", sessions, text)
			}
		})
	}
	for name, text := range map[string]string{"pasted": loginCookies, "pasted with spaces": spaces} {
		bot, client, _ := newSessionBot(t)
		englishUser(bot)
		client.sent = nil
		if err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: 2, ChatID: 2, MessageID: 78, Text: text}); err != nil {
			t.Fatal(err)
		}
		if len(client.deleted) != 1 || len(client.sent) != 1 {
			t.Errorf("%s: deleted %v, %d answers", name, client.deleted, len(client.sent))
		}
		wantText(t, client.sent[0].message.Text, stray)
	}
}

func TestCommandsWithTheNameOfTheBot(t *testing.T) {
	bot, client, store := newSessionBot(t)
	englishUser(bot)
	text := document(t, bot, client, "cookies.txt", "/Sessions@my_bot add youtube.com age", loginCookies)
	wantText(t, text, "for youtube.com is saved")
	if sessions, err := store.ListSessions(t.Context(), domain.OwnerOf(2)); err != nil || len(sessions) != 1 || !sessions[0].AgeVerified {
		t.Errorf("sessions = %+v, %v", sessions, err)
	}
	send(t, bot, 2, "/help@my_bot")
	wantText(t, client.sent[len(client.sent)-1].message.Text, "/sessions")
}

func TestListsAreStillRead(t *testing.T) {
	bot, client, _ := newSessionBot(t)
	englishUser(bot)
	text := document(t, bot, client, "cookie recipes.txt", "", videoURL+"\n")
	wantText(t, text, "Archive preview")
	if len(client.deleted) != 0 {
		t.Error("a list of links was deleted because of its name")
	}
}

func TestSessionDownloadFails(t *testing.T) {
	bot, client, _ := newSessionBot(t)
	englishUser(bot)
	client.downloadErr = errors.New("network is down")
	err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: 2, ChatID: 2, MessageID: 77, Text: "/sessions add youtube.com",
		Document: &ports.TelegramDocument{ID: "f", Name: "cookies.txt"}})
	if err == nil || len(client.deleted) != 1 {
		t.Errorf("err = %v, deleted %v", err, client.deleted)
	}
	for name, deleted := range map[string]int{"cookies.txt": 2, "links.txt": 2} { // the second file may stay
		before := len(client.sent)
		err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: 2, ChatID: 2, MessageID: 79, Document: &ports.TelegramDocument{ID: "f", Name: name}})
		if err == nil || len(client.sent) == before {
			t.Errorf("%s: %v", name, err)
		}
		if name == "cookies.txt" && len(client.deleted) != deleted {
			t.Errorf("deleted %v", client.deleted)
		}
	}
}

func TestSessionsWithoutStorage(t *testing.T) {
	bot, client, _ := newTestBot(t)
	englishUser(bot)
	send(t, bot, 2, "/sessions")
	wantText(t, lastSent(t, client).message.Text, "cannot save logins")
	send(t, bot, 2, "/help")
	rejectText(t, lastSent(t, client).message.Text, "/sessions")
	deleting := &deletingClient{fakeTelegramClient: client}
	bot.client = deleting
	wantText(t, document(t, bot, deleting, "cookies.txt", "/sessions add youtube.com", loginCookies), "cannot save logins", "I have deleted your message")
}

func TestPreviewOfAClosedVideo(t *testing.T) {
	bot, client, store := newSessionBot(t)
	englishUser(bot)
	resolver, ok := bot.intake.Resolver.(*fakeResolver)
	if !ok {
		t.Fatalf("resolver = %T", bot.intake.Resolver)
	}
	resolver.probeErr = map[string]error{videoURL: domain.ErrAgeRestricted}
	send(t, bot, 2, videoURL)
	preview := client.sent[len(client.sent)-1]
	wantText(t, preview.message.Text, "Archive preview", "waits until you add the login of an age-verified account")
	tap(t, bot, preview, "archive:")
	jobs, err := store.List(t.Context(), domain.JobFilter{UserID: 2}, domain.JobPage{})
	if err != nil || len(jobs) != 1 {
		t.Errorf("jobs = %+v, %v", jobs, err)
	}
	resolver.probeErr[videoURL] = domain.ErrMembersOnly
	send(t, bot, 2, videoURL)
	rejectText(t, client.sent[len(client.sent)-1].message.Text, "Archive preview")
}

// accountsOnly is a site that shows a playlist only to a visitor with a login.
type accountsOnly struct{ *fakeResolver }

func (s accountsOnly) Entries(ctx context.Context, url string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	if fetch.Session.IsZero() {
		return nil, domain.ErrLoginRequired
	}
	return s.fakeResolver.Entries(ctx, url, fetch)
}

func TestPreviewOfAListBehindALogin(t *testing.T) {
	bot, client, _ := newSessionBot(t)
	englishUser(bot)
	resolver, ok := bot.intake.Resolver.(*fakeResolver)
	if !ok {
		t.Fatalf("resolver = %T", bot.intake.Resolver)
	}
	const list = "https://www.youtube.com/playlist?list=PLaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	resolver.entries[list] = []ports.Entry{{ID: "aaaaaaaaaaa", Extractor: "youtube", URL: videoURL}, {ID: "bbbbbbbbbbb", Extractor: "youtube", URL: video2URL}}
	bot.intake.Resolver = accountsOnly{resolver}
	send(t, bot, 2, list)
	rejectText(t, client.sent[len(client.sent)-1].message.Text, "Archive preview")
	document(t, bot, client, "cookies.txt", "/sessions add youtube.com", loginCookies)
	send(t, bot, 2, list)
	wantText(t, client.sent[len(client.sent)-1].message.Text, "Archive preview", "2")
}

func TestOutcomesOfClosedVideos(t *testing.T) {
	bot, _, _ := newTestBot(t)
	bot.logins = &access.Sessions{}
	bot.repair = func(job domain.Job, problem string) string {
		return fmt.Sprintf("yt2aorg sessions add for %s of %d", problem, job.UserID)
	}
	for kind, want := range map[string]string{
		"session_age": "/sessions add youtube.com age", "session_login": "/sessions add youtube.com", "session_member": "/sessions add youtube.com member",
		"session_unreadable": "secret.key",
	} {
		job := domain.Job{ID: "j", URL: videoURL, State: domain.JobNeedsSession, ErrorKind: kind, Identifier: "youtube-x", UserID: 1}
		wantText(t, bot.completionText("en", job), want)
		if kind != "session_unreadable" {
			// The login of whoever looks at the job of somebody else does not help it.
			others := bot.formatTelegramJob("en", 2, job)
			wantText(t, others, "belongs to user 1", "yt2aorg sessions add for "+kind+" of 1")
			rejectText(t, others, "/sessions add")
			job.UserID = 0
			wantText(t, bot.formatTelegramJob("en", 1, job), "belongs to the server", "yt2aorg sessions add for "+kind+" of 0")
		}
		if bot.retryButtons("en", job) == nil || bot.stateText("en", job) != "Waiting for a login" {
			t.Errorf("%s: no way to go on", kind)
		}
	}
	waits := bot.statusNote("en", 1, domain.Job{ID: "j", State: domain.JobQueued, ErrorKind: "session_rests", NotBefore: bot.now().Add(time.Hour)})
	wantText(t, waits, "Paused until", "yours is not used for a while", "continues by itself")
	wantText(t, bot.completionText("en", domain.Job{ID: "j", State: domain.JobFailed, ErrorKind: "access_unclear"}), "gave no clear answer", "keep-private")
	wantText(t, bot.completionText("en", domain.Job{ID: "j", State: domain.JobBlocked, ErrorKind: "login_exposed"}), "other users of the server")
	kept := bot.completionText("en", domain.Job{ID: "j", State: domain.JobSkipped, ErrorKind: "kept_private", Identifier: "youtube-x"})
	wantText(t, kept, "private folder", "yt2aorg private publish")
	rejectText(t, kept, "archive.org/details")
	wantText(t, bot.completionText("en", domain.Job{State: domain.JobSkipped, ErrorKind: "private_content"}), "set the video to private")
}
