package access

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type sessionWriterFake struct {
	session domain.CookieSession
	err     error
}

func (s *sessionWriterFake) UpsertSession(_ context.Context, session domain.CookieSession) error {
	s.session = session
	return s.err
}

func TestSessionImporterValidatesAndStoresCookies(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &sessionWriterFake{}
	importer := SessionImporter{Store: store, Now: func() time.Time { return now }}
	session, err := importer.Import(t.Context(), domain.CookieSession{
		Name: "personal", Site: "WWW.YouTube.com", UserID: 42, AgeVerified: true,
	}, []byte(".example.test\tTRUE\t/\tTRUE\t1735776000\tSID\tsecret\n"))
	if err != nil {
		t.Fatal(err)
	}
	if session.ID == "" || session.ID != store.session.ID || session.UserID != 42 || session.Site != "youtube.com" ||
		!session.ExpiresAt.Equal(time.Unix(1735776000, 0).UTC()) ||
		string(session.Cookies) != string(store.session.Cookies) {
		t.Fatalf("imported session = %+v", session)
	}
	if !session.CreatedAt.Equal(now) {
		t.Fatalf("created at = %v, want %v", session.CreatedAt, now)
	}
}

func TestSessionImporterRejectsInvalidInputAndStoreFailure(t *testing.T) {
	importer := SessionImporter{Store: &sessionWriterFake{}}
	if _, err := importer.Import(t.Context(), domain.CookieSession{}, []byte("cookies")); err == nil {
		t.Fatal("invalid session metadata was accepted")
	}
	if _, err := importer.Import(t.Context(), domain.CookieSession{
		Name: "invalid", Site: "https://youtube.com", UserID: 1,
	}, []byte(".example.test\tTRUE\t/\tTRUE\t0\tSID\tsecret\n")); err == nil {
		t.Fatal("URL accepted as a session site")
	}
	if _, err := importer.Import(t.Context(), domain.CookieSession{
		Name: "invalid", Site: "youtube.com", UserID: 1,
	}, []byte("not a Netscape cookie row")); err == nil {
		t.Fatal("invalid cookie file was accepted")
	}
	want := errors.New("storage failed")
	importer.Store = &sessionWriterFake{err: want}
	if _, err := importer.Import(t.Context(), domain.CookieSession{
		Name: "personal", Site: "youtube.com", UserID: 1,
	}, []byte(".example.test\tTRUE\t/\tTRUE\t0\tSID\tsecret\n")); !errors.Is(err, want) {
		t.Fatalf("Import error = %v, want storage failure", err)
	}
}
