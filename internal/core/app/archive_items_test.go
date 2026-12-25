package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/iarchive"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// keyArchive answers CheckKeys with successive answers; the last repeats.
type keyArchive struct {
	*fakeArchive
	answers []error
	checks  int
	uploads []error
}

func (k *keyArchive) CheckKeys(context.Context) error {
	k.checks++
	return k.answers[min(k.checks, len(k.answers))-1]
}

func (k *keyArchive) Upload(ctx context.Context, item domain.Item) error {
	if len(k.uploads) > 0 {
		err := k.uploads[0]
		k.uploads = k.uploads[1:]
		if err != nil {
			return err
		}
	}
	return k.fakeArchive.Upload(ctx, item)
}

var errUnanswered = errors.New("no answer")

// TestArchiveChecksKeysBeforeDownloading checks that nothing is fetched from
// the site for keys that cannot upload it.
func TestArchiveChecksKeysBeforeDownloading(t *testing.T) {
	e := bulkEnv(3)
	a := e.archiver(t)
	store := &keyArchive{fakeArchive: e.archive, answers: []error{domain.ErrArchiveKeys}}
	a.Store = store
	rep, err := a.Archive(t.Context(), bulkURL, Options{Collection: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Count(StatusBlocked) != 3 {
		t.Fatalf("statuses = %v, want all blocked", statuses(rep))
	}
	for _, res := range rep.Results {
		if !errors.Is(res.Err, domain.ErrArchiveKeys) {
			t.Errorf("%s: err = %v, want rejected keys", res.URL, res.Err)
		}
	}
	if len(e.resolver.probed) != 0 || len(e.downloader.downloaded) != 0 || store.checks != 1 {
		t.Errorf("probed %v, downloaded %v, %d checks", e.resolver.probed, e.downloader.downloaded, store.checks)
	}
}

func TestArchiveKeyCheckOutcomes(t *testing.T) {
	for _, tt := range []struct {
		name       string
		opts       Options
		answers    []error
		uploads    []error
		wantStatus string
		wantChecks int
		downloads  int
	}{
		{"accepted keys are checked once", Options{}, []error{nil}, nil, "[done done done]", 1, 3},
		{"no answer does not stop archiving", Options{}, []error{errUnanswered}, nil, "[done done done]", 3, 3},
		{"dry run needs no keys", Options{DryRun: true}, []error{domain.ErrArchiveKeys}, nil, "[planned planned planned]", 0, 0},
		{"keys revoked during the run", Options{}, []error{nil}, []error{nil, domain.ErrArchiveKeys}, "[done blocked blocked]", 1, 2},
		{"no permission for the collection", Options{}, []error{nil}, []error{domain.ErrArchiveAccess}, "[blocked blocked blocked]", 1, 1},
		{"no permission for one item only", Options{}, []error{nil}, []error{nil, domain.ErrArchiveAccess}, "[done blocked done]", 1, 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := bulkEnv(3)
			a := e.archiver(t)
			store := &keyArchive{fakeArchive: e.archive, answers: tt.answers, uploads: tt.uploads}
			a.Store = store
			tt.opts.Collection = "c"
			rep, err := a.Archive(t.Context(), bulkURL, tt.opts)
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprint(statuses(rep)); got != tt.wantStatus {
				t.Errorf("statuses = %s, want %s", got, tt.wantStatus)
			}
			if store.checks != tt.wantChecks || len(e.downloader.downloaded) != tt.downloads {
				t.Errorf("checks = %d, downloads = %d; want %d and %d",
					store.checks, len(e.downloader.downloaded), tt.wantChecks, tt.downloads)
			}
			for _, res := range rep.Results {
				if res.Status == StatusBlocked && !errors.Is(res.Err, domain.ErrArchiveAccess) {
					t.Errorf("blocked because of %v", res.Err)
				}
			}
		})
	}
}

// TestRefusedUploadsOutweighTheKeyCheck covers a check that accepts keys which
// uploads do not: the second refusal in a row settles it, an accepted upload
// starts the count again. Each upload stands for one queued job.
func TestRefusedUploadsOutweighTheKeyCheck(t *testing.T) {
	refused := fmt.Errorf("put: %w", domain.ErrArchiveKeys)
	for _, tt := range []struct {
		name      string
		uploads   []error
		want      string
		downloads int
	}{
		{"always refused", []error{refused, refused, refused, refused}, "[blocked blocked blocked blocked]", 2},
		{"refused now and then", []error{refused, nil, refused, nil}, "[blocked done blocked done]", 4},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := bulkEnv(4)
			a := e.archiver(t)
			a.Store = &keyArchive{fakeArchive: e.archive, answers: []error{nil}, uploads: tt.uploads}
			var got []Status
			for _, entry := range e.resolver.entries[bulkURL] {
				e.resolver.entries[entry.URL] = []ports.Entry{entry}
				res := archiveLink(t, a, entry.URL, Options{})
				if res.Status == StatusBlocked && !errors.Is(res.Err, domain.ErrArchiveKeys) {
					t.Errorf("%s: %v, want rejected keys", entry.URL, res.Err)
				}
				got = append(got, res.Status)
			}
			if fmt.Sprint(got) != tt.want || len(e.downloader.downloaded) != tt.downloads {
				t.Errorf("statuses = %v, downloads = %d; want %s and %d", got, len(e.downloader.downloaded), tt.want, tt.downloads)
			}
		})
	}
}

// Uploads that run at the same time meet one mistake of the archive together, so
// it counts once.
func TestParallelRefusalsCountOnce(t *testing.T) {
	e := newEnv()
	a := e.archiver(t)
	a.Store = &keyArchive{fakeArchive: e.archive, answers: []error{nil}}
	for _, want := range []error{nil, nil, domain.ErrArchiveKeys} {
		if err := a.checkKeys(t.Context()); !errors.Is(err, want) {
			t.Fatalf("check = %v, want %v", err, want)
		}
		for range 3 {
			if err := a.noteRefusal(domain.ErrArchiveKeys, false); !errors.Is(err, domain.ErrArchiveKeys) {
				t.Fatalf("noteRefusal = %v, want the refusal", err)
			}
		}
	}
}

func TestArchiveKeyCheckCancelled(t *testing.T) {
	e := newEnv()
	a := e.archiver(t)
	ctx, cancel := context.WithCancel(t.Context())
	a.Store = &keyArchive{fakeArchive: e.archive, answers: []error{context.Canceled}}
	cancel()
	if err := a.checkKeys(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

// TestRejectedKeysCostOneDownload runs the real client against a server that
// rejects every upload and does not offer the key check. Each call stands for
// one queued job of the server, which shares the archiver.
func TestRejectedKeysCostOneDownload(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch {
		case r.Method == http.MethodPut:
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `<Error><Code>InvalidAccessKeyId</Code></Error>`)
		case r.URL.Path == "/advancedsearch.php":
			_, _ = io.WriteString(w, `{"response":{"numFound":0,"start":0,"docs":[]}}`)
		case r.URL.Path == "/":
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer server.Close()
	client, err := iarchive.New(iarchive.Credentials{AccessKey: "test-access", SecretKey: "test-secret"},
		iarchive.WithArchiveURL(server.URL), iarchive.WithS3URL(server.URL), iarchive.WithHTTPClient(server.Client()),
		iarchive.WithIdentifier(testIdentifier),
		iarchive.WithSleep(func(context.Context, time.Duration) error { return nil }))
	if err != nil {
		t.Fatal(err)
	}
	e := bulkEnv(3)
	a := e.archiver(t)
	a.Store = client
	for _, entry := range e.resolver.entries[bulkURL] {
		e.resolver.entries[entry.URL] = append(e.resolver.entries[entry.URL], entry)
		rep, err := a.ArchiveMany(t.Context(), []string{entry.URL}, Options{})
		if err != nil || len(rep.Results) != 1 || rep.Results[0].Status != StatusBlocked ||
			!errors.Is(rep.Results[0].Err, domain.ErrArchiveKeys) {
			t.Fatalf("%s: report = %+v, err = %v; want blocked by rejected keys", entry.URL, rep, err)
		}
		// Queued jobs belong to different users.
		if first := "vid00000000"; entry.ID != first && strings.Contains(rep.Results[0].Err.Error(), first) {
			t.Errorf("%s: error names the video of another job: %v", entry.URL, rep.Results[0].Err)
		}
	}
	if len(e.downloader.downloaded) != 1 {
		t.Errorf("downloaded %v for keys that were rejected once", e.downloader.downloaded)
	}
}

// refusingArchive refuses to create some items after a second. Accepting one
// takes a minute.
type refusingArchive struct {
	*fakeArchive
	refused []string
}

func (r refusingArchive) Upload(ctx context.Context, item domain.Item) error {
	if len(r.refused) == 0 || slices.Contains(r.refused, item.Identifier) {
		time.Sleep(time.Second)
		return domain.ErrArchiveAccess
	}
	time.Sleep(time.Minute)
	return r.fakeArchive.Upload(ctx, item)
}

// TestRefusedItemWhileOthersUpload checks when a refusal to create an item
// ends the run: not while another video may still prove that the collection
// accepts uploads.
func TestRefusedItemWhileOthersUpload(t *testing.T) {
	for _, tt := range []struct {
		name      string
		workers   int
		refused   []string // none means all
		want      string
		downloads int
	}{
		{"one item, one worker", 1, []string{"youtube-vid00000001"}, "[done blocked done done done]", 5},
		{"one item, two workers", 2, []string{"youtube-vid00000001"}, "[done blocked done done done]", 5},
		{"every item, one worker", 1, nil, "[blocked blocked blocked blocked blocked]", 1},
		{"every item, two workers", 2, nil, "[blocked blocked blocked blocked blocked]", 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := bulkEnv(5)
				a := e.archiver(t)
				a.Workers, a.Store = tt.workers, refusingArchive{fakeArchive: e.archive, refused: tt.refused}
				rep, err := a.Archive(t.Context(), bulkURL, Options{Collection: "c"})
				if err != nil {
					t.Fatal(err)
				}
				// Two workers may finish at the same moment, before the second
				// refusal stops the run.
				if got := fmt.Sprint(statuses(rep)); got != tt.want {
					t.Errorf("statuses = %s, want %s", got, tt.want)
				}
				if n := len(e.downloader.downloaded); n < tt.downloads || n > tt.downloads+tt.workers-1 {
					t.Errorf("%d downloads, want about %d", n, tt.downloads)
				}
			})
		})
	}
}

// TestSameItemIsTransferredOnce covers one video listed under two extractor
// names while several workers run.
func TestSameItemIsTransferredOnce(t *testing.T) {
	e := newEnv()
	const listed = "https://site.example/list"
	e.addVideo("https://site.example/v/1", "site", "1")
	e.resolver.entries[listed] = append(e.resolver.entries[listed], e.resolver.entries["https://site.example/v/1"][0])
	e.resolver.entries[listed][0].Extractor = "sitelist"
	a := e.archiver(t)
	a.Workers = 2
	a.Store = newSourceArchive(e.archive)
	a.Items = sourceItems{}
	a.Downloader = &slowDownloader{fakeDownloader: e.downloader}
	rep, err := a.ArchiveMany(t.Context(), []string{"https://site.example/v/1", listed}, Options{Collection: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Count(StatusDone) != 1 || rep.Count(StatusSkipped) != 1 || len(e.archive.uploaded) != 1 {
		t.Errorf("statuses = %v, uploads = %d; want one done, one skipped", statuses(rep), len(e.archive.uploaded))
	}
}

func TestItemLockCancelled(t *testing.T) {
	var locks itemLocks
	free, err := locks.lock(t.Context(), "item")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := locks.lock(ctx, "item"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if other, err := locks.lock(ctx, "other"); err != nil {
		t.Errorf("unrelated item: %v", err)
	} else {
		other()
	}
	free()
	if again, err := locks.lock(t.Context(), "item"); err != nil {
		t.Errorf("freed item: %v", err)
	} else {
		again()
	}
}

// TestStopAppliesToWorkersThatPause checks that a bot check also stops a
// worker that was pausing before its next video.
func TestStopAppliesToWorkersThatPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := bulkEnv(3)
		third := e.resolver.entries[bulkURL][2].URL
		second := e.resolver.entries[bulkURL][1].URL
		a := e.archiver(t)
		a.Workers = 2
		a.Resolver = delayedBotCheck{fakeResolver: e.resolver, url: second}
		a.Pause = func(context.Context) error { time.Sleep(time.Hour); return nil }
		rep, err := a.Archive(t.Context(), bulkURL, Options{Collection: "c"})
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(statuses(rep)); got != "[done blocked blocked]" {
			t.Errorf("statuses = %s", got)
		}
		for _, url := range e.resolver.probed {
			if url == third {
				t.Error("contacted the site after the bot check")
			}
		}
	})
}

// delayedBotCheck answers one video with a bot check after a minute. The
// others take a second, so that every worker gets a first video.
type delayedBotCheck struct {
	*fakeResolver
	url string
}

func (d delayedBotCheck) Probe(ctx context.Context, url string, o domain.FetchOptions) (domain.Info, error) {
	if url == d.url {
		time.Sleep(time.Minute)
		return domain.Info{}, domain.ErrBotCheck
	}
	time.Sleep(time.Second)
	return d.fakeResolver.Probe(ctx, url, o)
}

func TestNormalizeMeta(t *testing.T) {
	typed := map[string][]string{
		"Title": {"Mine"}, " Collection ": {"b", "c"}, "SUBJECT": {"x"}, "subject": {"y"},
		"External--ID": {"1"}, "licenseurl": {""},
	}
	want := map[string][]string{
		"title": {"Mine"}, "collection": {"b", "c"}, "subject": {"x", "y"},
		"external_id": {"1"}, "licenseurl": {""},
	}
	for range 50 {
		if got := normalizeMeta(typed); !reflect.DeepEqual(got, want) {
			t.Fatalf("normalizeMeta = %v, want %v", got, want)
		}
	}
	if normalizeMeta(nil) != nil {
		t.Error("nil metadata must stay nil")
	}
}

// TestArchiveTypedMetaKeyWins checks both entry points, which queued jobs and
// the command line use.
func TestArchiveTypedMetaKeyWins(t *testing.T) {
	opts := Options{Collection: "generated", Meta: map[string][]string{"Title": {"Mine"}, "Collection": {"typed"}}}
	runs := map[string]func(*Archiver) (Report, error){
		"one link":     func(a *Archiver) (Report, error) { return a.Archive(t.Context(), videoURL, opts) },
		"several link": func(a *Archiver) (Report, error) { return a.ArchiveMany(t.Context(), []string{videoURL}, opts) },
	}
	for name, run := range runs {
		t.Run(name, func(t *testing.T) {
			e := newEnv()
			if _, err := run(e.archiver(t)); err != nil {
				t.Fatal(err)
			}
			want := domain.Metadata{"title": {"Mine"}, "collection": {"typed"}}
			if got := e.archive.uploaded[0].Metadata; !reflect.DeepEqual(got, want) {
				t.Errorf("metadata = %v, want %v", got, want)
			}
		})
	}
}

func TestPermanentArchiveErrorsAreBlocked(t *testing.T) {
	for _, err := range []error{
		domain.ErrArchiveAccess, domain.ErrArchiveKeys, domain.ErrIdentifierTaken, domain.ErrRemoteFileDiffers,
	} {
		if r := ResultFor("u", fmt.Errorf("upload: %w", err)); r.Status != StatusBlocked {
			t.Errorf("%v: status = %s, want blocked", err, r.Status)
		}
	}
}
