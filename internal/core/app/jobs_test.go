package app

import (
	"errors"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestJobSubmitterNormalizesAndEnqueuesOneVideoPerJob(t *testing.T) {
	t.Parallel()

	store, err := sqlstore.Open(t.Context(), t.TempDir()+"/jobs.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	resolver := &fakeResolver{
		entries: map[string][]ports.Entry{
			"https://example.test/list": {
				{ID: "one", Extractor: "generic", URL: "https://example.test/one"},
				{ID: "two", Extractor: "generic", URL: "https://example.test/two"},
				{ID: "one", Extractor: "generic", URL: "https://example.test/one"},
			},
		},
	}
	submitter := JobSubmitter{Store: store, Resolver: resolver}
	jobs, err := submitter.Submit(t.Context(), []string{"https://example.test/list"}, Options{
		Collection: "preservation",
		Fetch:      domain.FetchOptions{Proxy: "socks5://203.0.113.2:1080"},
	}, 7, 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[0].UserID != 7 || jobs[1].ChatID != 9 {
		t.Fatalf("jobs = %+v", jobs)
	}
	if jobs[0].Options.Collection != "preservation" || jobs[0].Options.Fetch.Proxy == "" {
		t.Fatalf("options = %+v", jobs[0].Options)
	}
	persisted, err := store.List(t.Context(), domain.JobFilter{}, domain.JobPage{})
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted) != 2 {
		t.Fatalf("persisted = %+v", persisted)
	}
}

func TestJobSubmitterRequiresCollectionAndClassifiesResolution(t *testing.T) {
	t.Parallel()

	store, err := sqlstore.Open(t.Context(), t.TempDir()+"/jobs.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	resolver := &fakeResolver{entries: map[string][]ports.Entry{
		"list": {
			{ID: "one", Extractor: "generic", URL: "https://example.test/one"},
			{ID: "two", Extractor: "generic", URL: "https://example.test/two"},
		},
	}}
	submitter := JobSubmitter{Store: store, Resolver: resolver}
	if _, err := submitter.Submit(t.Context(), []string{"list"}, Options{}, 0, 0); !errors.Is(err, ErrCollectionRequired) {
		t.Fatalf("collection error = %v", err)
	}
	resolver.entriesErr = domain.ErrBotCheck
	if _, err := submitter.Submit(t.Context(), []string{"blocked"}, Options{Collection: "x"}, 0, 0); !errors.Is(err, domain.ErrBotCheck) {
		t.Fatalf("resolver error = %v", err)
	}
}
