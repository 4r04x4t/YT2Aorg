package bot

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/secretbox"
	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestSessionImportPersistsEncryptedAndCanBeSelectedByOwner(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "jobs.db")
	store, err := sqlstore.Open(t.Context(), path, sqlstore.WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	bot, client, _ := newTestBot(t)
	bot.store = store
	client.download = []byte(".youtube.com\tTRUE\t/\tTRUE\t0\tSID\tsecret-marker\n")
	err = bot.Handle(t.Context(), ports.TelegramUpdate{
		UserID: 2, ChatID: 101, Text: "/session add mine youtube.com --age-verified",
		Document: &ports.TelegramDocument{ID: "doc", Name: "cookies.txt", Size: int64(len(client.download))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- path is under t.TempDir
	if err != nil || bytes.Contains(raw, []byte("secret-marker")) {
		t.Fatalf("cookie appeared in database or database could not be read: %v", err)
	}
	store, err = sqlstore.Open(t.Context(), path, sqlstore.WithSecretBox(box))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	pool := access.SessionPool{Store: store}
	filter := domain.SessionFilter{UserID: 2, Site: "youtube.com"}
	selected, err := pool.Select(t.Context(), filter, access.SessionRequirements{AgeVerified: true}, "job")
	if err != nil || !bytes.Contains(selected.Cookies, []byte("secret-marker")) {
		t.Fatalf("owner cannot select imported session: %v", err)
	}
	filter.UserID = 1
	if _, err := pool.Select(t.Context(), filter, access.SessionRequirements{}, "other"); !errors.Is(err, access.ErrNoHealthySession) {
		t.Fatalf("other user selected imported session: %v", err)
	}
}

type sessionImportStore struct {
	ports.JobStore
	session  domain.CookieSession
	sessions []domain.CookieSession
	err      error
}

type sessionPreviewResolver struct {
	fetches []domain.FetchOptions
}

func (r *sessionPreviewResolver) Entries(_ context.Context, raw string, fetch domain.FetchOptions) ([]ports.Entry, error) {
	r.fetches = append(r.fetches, fetch)
	return []ports.Entry{{URL: raw}}, nil
}

func (r *sessionPreviewResolver) Probe(_ context.Context, raw string, fetch domain.FetchOptions) (domain.Info, error) {
	r.fetches = append(r.fetches, fetch)
	return domain.Info{WebpageURL: raw, Title: "video"}, nil
}

func TestSessionAccessIsUsedForPreviewButNotPersisted(t *testing.T) {
	bot, _, _ := newTestBot(t)
	resolver := &sessionPreviewResolver{}
	bot.resolver = resolver
	bot.previewFetch = func(_ context.Context, userID int64, raw string, fetch domain.FetchOptions) (domain.FetchOptions, error) {
		if userID != 2 || raw != videoURL {
			t.Fatalf("unexpected preview scope: user=%d URL=%q", userID, raw)
		}
		fetch.CookieData = []byte("private-cookie")
		fetch.Proxy = "http://private-proxy"
		return fetch, nil
	}
	preview, err := bot.preview(t.Context(), User{ID: 2}, 2, videoURL, "en")
	if err != nil {
		t.Fatal(err)
	}
	if len(resolver.fetches) != 2 {
		t.Fatalf("resolver calls = %d, want 2", len(resolver.fetches))
	}
	for _, fetch := range resolver.fetches {
		if string(fetch.CookieData) != "private-cookie" || fetch.Proxy != "http://private-proxy" {
			t.Fatal("selected access did not reach both preview calls")
		}
	}
	if len(preview.Options.Fetch.CookieData) != 0 || preview.Options.Fetch.Proxy != "" {
		t.Fatal("preview retained private access")
	}
}

func TestSessionAccessFailureStopsPreview(t *testing.T) {
	bot, _, _ := newTestBot(t)
	resolver := &sessionPreviewResolver{}
	bot.resolver = resolver
	expected := errors.New("access store unavailable")
	bot.previewFetch = func(context.Context, int64, string, domain.FetchOptions) (domain.FetchOptions, error) {
		return domain.FetchOptions{}, expected
	}
	if _, err := bot.preview(t.Context(), User{ID: 2}, 2, videoURL, "en"); !errors.Is(err, expected) {
		t.Fatalf("preview error = %v", err)
	}
	if len(resolver.fetches) != 0 {
		t.Fatal("preview continued after access selection failed")
	}
}

func TestAgeRestrictedPreviewExplainsHowToImportSession(t *testing.T) {
	bot, client, _ := newTestBot(t)
	bot.resolver = &fakeResolver{entriesErr: domain.ErrAgeRestricted}
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{
		UserID: 1, ChatID: 100, Text: videoURL, LanguageCode: "en",
	}); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	if len(sent) != 1 || !strings.Contains(sent[0].message.Text, "/session add") ||
		!strings.Contains(sent[0].message.Text, "--age-verified") {
		t.Fatalf("age-restricted preview response = %+v", sent)
	}
}

func (s *sessionImportStore) UpsertSession(_ context.Context, session domain.CookieSession) error {
	s.session = session
	return s.err
}

func (s *sessionImportStore) ListSessions(_ context.Context, filter domain.SessionFilter) ([]domain.CookieSession, error) {
	var result []domain.CookieSession
	for _, session := range s.sessions {
		if session.UserID == filter.UserID {
			result = append(result, session)
		}
	}
	return result, s.err
}

func (s *sessionImportStore) DeleteSession(_ context.Context, id string, userID int64) error {
	if s.err != nil {
		return s.err
	}
	for i, session := range s.sessions {
		if session.ID == id && session.UserID == userID {
			s.sessions = append(s.sessions[:i], s.sessions[i+1:]...)
			return nil
		}
	}
	return domain.ErrAccessNotFound
}

func TestSessionDocumentImportsForSenderOnly(t *testing.T) {
	bot, client, jobs := newTestBot(t)
	store := &sessionImportStore{JobStore: jobs}
	bot.store = store
	client.download = []byte("# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t0\tSID\tsecret-marker\n")
	err := bot.Handle(t.Context(), ports.TelegramUpdate{
		UserID: 2, ChatID: 101, Text: "/session add personal youtube.com --age-verified --member --channel=channel1",
		Document: &ports.TelegramDocument{ID: "document", Name: "cookies.txt", Size: int64(len(client.download))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if store.session.UserID != 2 || store.session.Site != "youtube.com" ||
		store.session.Name != "personal" || !store.session.AgeVerified || !store.session.Member ||
		store.session.ChannelID != "channel1" || !strings.Contains(string(store.session.Cookies), "secret-marker") {
		t.Fatalf("unexpected imported session metadata: user=%d site=%q name=%q age=%v member=%v channel=%q",
			store.session.UserID, store.session.Site, store.session.Name, store.session.AgeVerified,
			store.session.Member, store.session.ChannelID)
	}
	sent, _, _ := client.snapshot()
	if len(sent) != 1 || strings.Contains(sent[0].message.Text, "secret-marker") {
		t.Fatalf("import response leaked cookies: %+v", sent)
	}
}

func TestSessionListReportsExpiryAndCooldown(t *testing.T) {
	bot, client, jobs := newTestBot(t)
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	bot.Now = func() time.Time { return now }
	bot.store = &sessionImportStore{JobStore: jobs, sessions: []domain.CookieSession{
		{ID: "expired", UserID: 1, Name: "old", Site: "youtube.com", ExpiresAt: now, Cookies: []byte("secret-cookie")},
		{ID: "active", UserID: 1, Name: "new", Site: "youtube.com", ExpiresAt: now.Add(time.Hour), CooldownUntil: now.Add(time.Minute)},
		{ID: "other", UserID: 2, Name: "private", Site: "youtube.com"},
	}}
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: 1, ChatID: 100, Text: "/session list", LanguageCode: "en"}); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	got := sent[len(sent)-1].message.Text
	for _, want := range []string{"expired 2026-12-10T00:00:00Z", "expires 2026-12-10T01:00:00Z", "cooling until 2026-12-10T00:01:00Z"} {
		if !strings.Contains(got, want) {
			t.Fatalf("session list missing %q: %q", want, got)
		}
	}
	if strings.Contains(got, "secret-cookie") || strings.Contains(got, "private") {
		t.Fatalf("session list leaked private data: %q", got)
	}
}

func TestSessionManagementIsOwnerScoped(t *testing.T) {
	bot, client, jobs := newTestBot(t)
	store := &sessionImportStore{JobStore: jobs, sessions: []domain.CookieSession{
		{ID: "one", UserID: 1, Name: "first", Site: "youtube.com", Cookies: []byte("secret-one")},
		{ID: "two", UserID: 2, Name: "second", Site: "youtube.com", Cookies: []byte("secret-two")},
	}}
	bot.store = store
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: 1, ChatID: 100, Text: "/session list"}); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	got := sent[len(sent)-1].message.Text
	if !strings.Contains(got, "one") || strings.Contains(got, "two") || strings.Contains(got, "secret") {
		t.Fatalf("unexpected session listing: %q", got)
	}
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: 1, ChatID: 100, Text: "/session remove two"}); err != nil {
		t.Fatal(err)
	}
	if len(store.sessions) != 2 {
		t.Fatal("removed another user's session")
	}
	if err := bot.Handle(t.Context(), ports.TelegramUpdate{UserID: 1, ChatID: 100, Text: "/session remove one"}); err != nil {
		t.Fatal(err)
	}
	if len(store.sessions) != 1 || store.sessions[0].ID != "two" {
		t.Fatal("owner could not remove their session")
	}
}

func TestSessionImportCommandRejectsUnsupportedScopesAndNormalizesSite(t *testing.T) {
	session, ok := parseSessionCommand(strings.Fields("/session add mine www.youtube.com --age-verified"), 2)
	if !ok || session.Site != "youtube.com" || !session.AgeVerified {
		t.Fatalf("unexpected normalized session: %+v", session)
	}
	for _, command := range []string{
		"/session add mine youtube.com --channel=",
		"/session add mine https://youtube.com",
		"/session add mine youtube.com:443",
		"/session add mine www.",
		"/session add mine youtube.com --unknown",
	} {
		if _, ok := parseSessionCommand(strings.Fields(command), 2); ok {
			t.Fatalf("accepted invalid command %q", command)
		}
	}
}

func TestSessionImportRejectsOversizeAndDownloadFailures(t *testing.T) {
	bot, client, jobs := newTestBot(t)
	store := &sessionImportStore{JobStore: jobs}
	bot.store = store
	update := ports.TelegramUpdate{
		UserID: 1, ChatID: 100, Text: "/session add mine youtube.com",
		Document: &ports.TelegramDocument{ID: "doc", Name: "cookies.txt", Size: maxTelegramDocumentBytes + 1},
	}
	if err := bot.Handle(t.Context(), update); err != nil {
		t.Fatal(err)
	}
	sent, _, _ := client.snapshot()
	if !strings.Contains(strings.ToLower(sent[len(sent)-1].message.Text), "large") || store.session.ID != "" {
		t.Fatal("oversized document was not rejected")
	}
	update.Document.Size = 1
	client.download = make([]byte, maxTelegramDocumentBytes+1)
	if err := bot.Handle(t.Context(), update); err != nil {
		t.Fatal(err)
	}
	if store.session.ID != "" {
		t.Fatal("oversized downloaded document was stored")
	}
	client.downloadErr = errors.New("download failed")
	if err := bot.Handle(t.Context(), update); !errors.Is(err, client.downloadErr) {
		t.Fatalf("download error = %v", err)
	}
}

func TestSessionManagementReportsStorageErrors(t *testing.T) {
	bot, _, jobs := newTestBot(t)
	store := &sessionImportStore{JobStore: jobs}
	bot.store = store
	update := ports.TelegramUpdate{UserID: 1, ChatID: 100, Text: "/session list"}
	if err := bot.Handle(t.Context(), update); err != nil {
		t.Fatal(err)
	}
	store.err = errors.New("list failed")
	if err := bot.Handle(t.Context(), update); !errors.Is(err, store.err) {
		t.Fatalf("list error = %v", err)
	}
	update.Text = "/session remove id"
	if err := bot.Handle(t.Context(), update); !errors.Is(err, store.err) {
		t.Fatalf("remove error = %v", err)
	}
}

func TestSessionCommandsRequireStorageAndValidDocument(t *testing.T) {
	bot, client, jobs := newTestBot(t)
	bot.store = struct{ ports.JobStore }{jobs}
	update := ports.TelegramUpdate{UserID: 1, ChatID: 100}
	for _, command := range []string{"/session list", "/session remove id"} {
		update.Text = command
		if err := bot.Handle(t.Context(), update); err == nil {
			t.Fatalf("%q succeeded without session storage", command)
		}
	}
	update.Text = "/session add mine youtube.com"
	for _, doc := range []*ports.TelegramDocument{
		nil, {ID: "doc", Name: "cookies.json"}, {ID: "doc", Name: "cookies.txt", Size: -1},
	} {
		update.Document = doc
		if err := bot.Handle(t.Context(), update); err != nil {
			t.Fatal(err)
		}
	}
	update.Document = &ports.TelegramDocument{ID: "doc", Name: "cookies.txt"}
	client.download = []byte(".youtube.com\tTRUE\t/\tTRUE\t0\tSID\tsecret\n")
	if err := bot.Handle(t.Context(), update); err == nil {
		t.Fatal("import succeeded without session storage")
	}
}

func TestSessionDocumentRejectsInvalidInputAndStorageErrors(t *testing.T) {
	bot, client, jobs := newTestBot(t)
	store := &sessionImportStore{JobStore: jobs}
	bot.store = store
	client.download = []byte("not-a-cookie-file")
	update := ports.TelegramUpdate{
		UserID: 1, ChatID: 100, Text: "/session add mine youtube.com --age-verified",
		Document: &ports.TelegramDocument{ID: "document", Name: "cookies.txt", Size: 17},
	}
	if err := bot.Handle(t.Context(), update); err == nil {
		t.Fatal("invalid cookie file was accepted")
	}
	if store.session.ID != "" {
		t.Fatal("invalid cookies were stored")
	}
	client.download = []byte(".youtube.com\tTRUE\t/\tTRUE\t0\tSID\tsecret-marker\n")
	store.err = errors.New("storage failed")
	if err := bot.Handle(t.Context(), update); !errors.Is(err, store.err) {
		t.Fatalf("storage error = %v", err)
	}
	for _, outgoing := range client.sent {
		if strings.Contains(outgoing.message.Text, "secret-marker") {
			t.Fatal("response contains a cookie value")
		}
	}
}
