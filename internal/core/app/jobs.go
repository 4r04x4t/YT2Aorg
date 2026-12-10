package app

import (
	"context"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// JobSubmitter resolves user-supplied links and persists one durable job per
// video. Playlists and channels are expanded before they enter the queue.
type JobSubmitter struct {
	Store    ports.JobStore
	Resolver ports.Resolver
}

// Submit resolves and deduplicates urls, then enqueues each video with the
// same immutable archive-options snapshot and owner.
func (s JobSubmitter) Submit(
	ctx context.Context,
	urls []string,
	options Options,
	userID, chatID int64,
) ([]domain.Job, error) {
	entries, err := s.resolve(ctx, urls, options.Fetch)
	if err != nil {
		return nil, err
	}
	if len(entries) > 1 && options.Collection == "" {
		return nil, ErrCollectionRequired
	}
	jobs := make([]domain.Job, 0, len(entries))
	for _, entry := range entries {
		job, err := s.Store.Enqueue(ctx, domain.Job{
			URL:     entry.URL,
			Options: JobOptions(options),
			UserID:  userID,
			ChatID:  chatID,
		})
		if err != nil {
			return nil, fmt.Errorf("enqueue %s: %w", entry.URL, err)
		}
		jobs = append(jobs, job)
	}
	return jobs, nil
}

// JobOptions snapshots an archive run for durable queue storage.
func JobOptions(options Options) domain.JobOptions {
	return domain.JobOptions{
		Collection:         options.Collection,
		Fetch:              options.Fetch.Durable(),
		Meta:               cloneJobMetadata(options.Meta),
		FillIncomplete:     options.FillIncomplete,
		IncludeMembersOnly: options.IncludeMembersOnly,
		DryRun:             options.DryRun,
	}
}

func cloneJobMetadata(metadata domain.Metadata) domain.Metadata {
	if metadata == nil {
		return nil
	}
	cloned := make(domain.Metadata, len(metadata))
	for key, values := range metadata {
		cloned[key] = append([]string(nil), values...)
	}
	return cloned
}

func (s JobSubmitter) resolve(
	ctx context.Context,
	urls []string,
	fetch domain.FetchOptions,
) ([]ports.Entry, error) {
	seen := make(map[string]bool)
	var entries []ports.Entry
	for _, url := range urls {
		found, err := s.Resolver.Entries(ctx, url, fetch)
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", url, err)
		}
		for _, entry := range found {
			key := entryKey(entry)
			if !seen[key] {
				seen[key] = true
				entries = append(entries, entry)
			}
		}
	}
	return entries, nil
}
