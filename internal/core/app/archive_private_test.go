package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/metadata"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// realItems uses the production rules for names and addresses.
type realItems struct{}

func (realItems) Identifier(info domain.Info) string { return metadata.Identifier(info) }

func (realItems) Metadata(info domain.Info, collection string, custom map[string][]string) domain.Metadata {
	return metadata.Build(info, metadata.BuildOptions{Collection: collection, Custom: custom})
}

func (realItems) Scrub(raw []byte) ([]byte, error) { return metadata.Scrub(raw) }

// askedArchive records the identifiers the archive was asked about.
type askedArchive struct {
	*fakeArchive
	asked []string
}

func (a *askedArchive) Find(ctx context.Context, info domain.Info) (domain.ExistingItem, bool, error) {
	a.asked = append(a.asked, metadata.Identifier(info))
	return a.fakeArchive.Find(ctx, info)
}

// TestArchiveRefusesPrivateLink covers a direct link whose signature would
// become the name of the item: nothing may be sent to the archive or
// downloaded, and trying again cannot help.
func TestArchiveRefusesPrivateLink(t *testing.T) {
	const secret = "4f1c9b7a2e8d4c6fa0b1c2d3e4f50617" // #nosec G101 -- invented
	signed := "https://media.example/get?name=film&token=" + secret
	named := "get?name=film&token=" + secret
	for _, tt := range []struct {
		name, link, listedID, page string
		dryRun                     bool
	}{
		{name: "listed", link: signed, listedID: named, page: signed},
		{name: "only the metadata shows it", link: "https://media.example/film", listedID: "film", page: signed},
		{name: "dry run", link: "https://media.example/film", listedID: "film", page: signed, dryRun: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv()
			info := testInfo(named, tt.page)
			info.Extractor = "generic"
			e.resolver.entries[tt.link] = []ports.Entry{{ID: tt.listedID, Extractor: "generic", URL: tt.link}}
			e.resolver.infos[tt.link] = info
			a := e.archiver(t)
			store := &askedArchive{fakeArchive: e.archive}
			a.Store, a.Items = store, realItems{}
			rep, err := a.ArchiveMany(t.Context(), []string{tt.link}, Options{DryRun: tt.dryRun})
			if err != nil || len(rep.Results) != 1 {
				t.Fatalf("results = %+v, err = %v", rep.Results, err)
			}
			res := rep.Results[0]
			if res.Status != StatusBlocked || !errors.Is(res.Err, domain.ErrPrivateLink) {
				t.Fatalf("status = %s, err = %v; want blocked with ErrPrivateLink", res.Status, res.Err)
			}
			if strings.Contains(res.Identifier+res.Err.Error(), secret) {
				t.Errorf("the refusal repeats the secret: %q, %v", res.Identifier, res.Err)
			}
			if len(e.downloader.downloaded) != 0 || len(e.archive.uploaded) != 0 {
				t.Errorf("downloads = %d, uploads = %d; want none", len(e.downloader.downloaded), len(e.archive.uploaded))
			}
			if strings.Contains(strings.Join(store.asked, " "), secret) {
				t.Errorf("the archive was asked for %q", store.asked)
			}
			for _, ev := range e.events {
				if strings.Contains(ev.Identifier, secret) {
					t.Errorf("event %s names the item after the secret", ev.Kind)
				}
			}
		})
	}
}

// privatePages is an archive.org and two pages that differ only in a parameter
// that is not published, so that an item of either has the same address.
func privatePages(t *testing.T) (restart func() *Archiver, films [2]string, m *miniArchive) {
	t.Helper()
	e, m := newEnv(), &miniArchive{}
	films = [2]string{"https://site.example/player.php?token=film1", "https://site.example/player.php?token=film2"}
	for _, film := range films {
		e.addPage(film, film, "generic", "player")
	}
	return func() *Archiver { return e.tubeupArchiver(t, m) }, films, m
}

func withSource(source string) Options {
	return Options{Meta: map[string][]string{"originalurl": {source}}}
}

// TestArchiveTellsPagesWithPrivatePartsApart covers an item with the published
// address of such a page. It proves neither that the video is archived nor that
// the item belongs to another one, so the result must claim neither.
func TestArchiveTellsPagesWithPrivatePartsApart(t *testing.T) {
	restart, films, m := privatePages(t)
	a := restart()
	wantResult(t, "first film", archiveLink(t, a, films[0], Options{}), StatusDone, nil)
	wantResult(t, "same link again", archiveLink(t, a, films[0], Options{}), StatusSkipped, domain.ErrAlreadyArchived)
	files := len(m.names())
	for _, tt := range []struct {
		name string
		a    *Archiver
		link string
		opts Options
	}{
		{"other film, same process", a, films[1], Options{}},
		{"other film, after a restart", restart(), films[1], Options{}},
		{"same film, after a restart", restart(), films[0], Options{}},
		{"other film with a source of its own", restart(), films[1], withSource("https://site.example/film2")},
		{"the same in one process", a, films[1], withSource("https://site.example/film2")},
	} {
		res := archiveLink(t, tt.a, tt.link, tt.opts)
		if res.Status != StatusBlocked || !errors.Is(res.Err, domain.ErrItemUncertain) || errors.Is(res.Err, domain.ErrIdentifierTaken) {
			t.Errorf("%s: status = %s, err = %v; want ErrItemUncertain", tt.name, res.Status, res.Err)
			continue
		}
		// The bot links to the item by its identifier. ItemURL stays empty,
		// because it says where the video of this job is.
		if text := res.Err.Error(); res.Identifier != "generic-player" || res.ItemURL != "" ||
			!strings.Contains(text, "https://archive.org/details/generic-player") || strings.Contains(text, "token") {
			t.Errorf("%s: result = %+v; want the item's page and no private part", tt.name, res)
		}
	}
	if len(m.names()) != files {
		t.Errorf("files = %v, want nothing added", m.names())
	}
}

// TestArchiveComparesCustomSource covers an item that was created with a source
// set by the user: that source tells the two pages apart.
func TestArchiveComparesCustomSource(t *testing.T) {
	restart, films, _ := privatePages(t)
	first, second := withSource("https://site.example/film1"), withSource("https://site.example/film2")
	wantResult(t, "first film", archiveLink(t, restart(), films[0], first), StatusDone, nil)
	wantResult(t, "again", archiveLink(t, restart(), films[0], first), StatusSkipped, domain.ErrAlreadyArchived)
	wantResult(t, "other film", archiveLink(t, restart(), films[1], second), StatusBlocked, domain.ErrIdentifierTaken)
}

// TestArchiveKnowsWhatNeverNamesAVideo archives a link again after a restart.
// The sign-in and the IDs of the person who shared the link are not published,
// but they do not make it doubtful which video it is.
func TestArchiveKnowsWhatNeverNamesAVideo(t *testing.T) {
	for _, tt := range []struct {
		link string
		want error
	}{
		{"https://user:pw@site.example/show/player.php", domain.ErrAlreadyArchived},
		{"https://site.example/player.php?fbclid=IwAR0abc", domain.ErrAlreadyArchived},
		{"https://site.example/player.php?v=5&igsh=MzRlODBiNWFlZA==", domain.ErrAlreadyArchived},
		{"https://user:pw@site.example/player.php?token=film1", domain.ErrItemUncertain},
		{"https://site.example/player.php?sid=1234567890abcdef", domain.ErrItemUncertain},
		{"https://site.example/player.php?si=film1", domain.ErrItemUncertain}, // a share ID only on some sites
		{"https://site.example/index.m3u8?token=film1", domain.ErrItemUncertain},
	} {
		e, m := newEnv(), &miniArchive{}
		e.addPage(tt.link, tt.link, "generic", "player")
		wantResult(t, tt.link, archiveLink(t, e.tubeupArchiver(t, m), tt.link, Options{}), StatusDone, nil)
		if res := archiveLink(t, e.tubeupArchiver(t, m), tt.link, Options{}); !errors.Is(res.Err, tt.want) {
			t.Errorf("%s again: %s, %v; want %v", tt.link, res.Status, res.Err, tt.want)
		}
	}
}

// TestInterruptedUploadOfPrivatePage covers an item that the archive lists only
// after the server was restarted. An earlier run of the job sent it there.
func TestInterruptedUploadOfPrivatePage(t *testing.T) {
	restart, films, m := privatePages(t)
	m.set(func(m *miniArchive) { m.hidden = true })
	res := archiveLink(t, restart(), films[0], Options{})
	wantResult(t, "not listed in time", res, StatusFailed, nil)
	m.set(func(m *miniArchive) { m.hidden = false })
	again := archiveLink(t, restart(), films[0], Options{UnverifiedItemIdentifier: res.Identifier})
	wantResult(t, "after the restart", again, StatusBlocked, domain.ErrItemOwnershipUnverified)
	proven := Options{UnverifiedItemIdentifier: "generic-other", ResumeIdentifier: res.Identifier}
	wantResult(t, "with proof of the owner", archiveLink(t, restart(), films[0], proven), StatusDone, nil)
}

// TestRetriedJobOfAPrivatePageStaysUncertain covers a queued job that stopped at
// such an item. It has sent nothing there, so a retry must not ask whose item it
// is: the user may well own the item of the other page, and the job would then
// end as done although its video is nowhere.
func TestRetriedJobOfAPrivatePageStaysUncertain(t *testing.T) {
	restart, films, m := privatePages(t)
	first := archiveLink(t, restart(), films[0], Options{})
	wantResult(t, "first film", first, StatusDone, nil)
	files := len(m.names())
	for name, proof := range map[string]*UploadProof{
		"retried":                       {},
		"declared to be the user's own": {OwnItem: first.Identifier},
	} {
		proof.Now = time.Now
		proof.Save = func(context.Context, domain.UploadJournal) error { return nil }
		opts := Options{UnverifiedItemIdentifier: first.Identifier, Proof: proof, FillIncomplete: proof.OwnItem != ""}
		wantResult(t, name, archiveLink(t, restart(), films[1], opts), StatusBlocked, domain.ErrItemUncertain)
	}
	if got := len(m.names()); got != files {
		t.Errorf("the item has %d files, want the %d of the first film", got, files)
	}
}

// TestPrivatePageFindsAnItemWithoutVideo covers an item that cannot be mistaken
// for the archived video, because it holds none.
func TestPrivatePageFindsAnItemWithoutVideo(t *testing.T) {
	restart, films, m := privatePages(t)
	m.set(func(m *miniArchive) {
		m.items = map[string]*miniItem{"generic-player": {source: "https://site.example/player.php",
			files: map[string]map[string]string{"notes.txt": {"name": "notes.txt", "size": "1"}}}}
	})
	wantResult(t, "item without video", archiveLink(t, restart(), films[0], Options{}), StatusBlocked, domain.ErrIncompleteItem)
}

// TestArchiveKeepsPagesWithPrivatePartsOutOfOnePendingItem covers the time in
// which the archive does not list the first page's item yet.
func TestArchiveKeepsPagesWithPrivatePartsOutOfOnePendingItem(t *testing.T) {
	films := []string{"https://site.example/player.php?token=film1", "https://site.example/player.php?token=film2"}
	e := newEnv()
	for _, film := range films {
		e.addVideo(film, "generic", "player")
	}
	e.archive.verifyErr = errors.New("not listed in time")
	a := e.archiver(t)
	a.Store, a.Items = newSourceArchive(e.archive), cleaningItems{}
	rep, err := a.ArchiveMany(t.Context(), films, Options{Collection: "c"})
	if err != nil || len(rep.Results) != 2 || !errors.Is(rep.Results[1].Err, ErrItemPending) {
		t.Fatalf("results = %+v, err = %v; want ErrItemPending for the second", rep.Results, err)
	}
	if len(e.archive.uploaded) != 1 {
		t.Errorf("uploads = %d, want 1", len(e.archive.uploaded))
	}
}
