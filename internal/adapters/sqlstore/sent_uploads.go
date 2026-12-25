package sqlstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var _ ports.SentMemory = (*Store)(nil)

// SentUploads implements ports.SentMemory. A job that is done or skipped has seen its
// files in the item, so nobody waits for them any more.
func (s *Store) SentUploads(ctx context.Context, identifier, except string) (sent []domain.SentUpload, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT '', 0, journal FROM sent_uploads WHERE identifier = ?
		UNION ALL
		SELECT id, state IN ('queued', 'leased', 'downloading', 'uploading', 'verifying'), json_extract(options, '$.upload') FROM jobs
		WHERE kind = 'video' AND state NOT IN ('done', 'skipped') AND id <> ?
			AND json_extract(options, '$.upload.identifier') = ?`, identifier, except, identifier)
	if err != nil {
		return nil, fmt.Errorf("read sent uploads: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var upload domain.SentUpload
		var journal string
		if err := rows.Scan(&upload.Job, &upload.Goes, &journal); err != nil {
			return nil, fmt.Errorf("read sent upload: %w", err)
		}
		if err := json.Unmarshal([]byte(journal), &upload.Journal); err != nil {
			return nil, fmt.Errorf("decode what was sent to %s: %w", identifier, err)
		}
		sent = append(sent, upload)
	}
	return sent, rows.Err()
}

// NoteSentUpload implements ports.SentMemory.
func (s *Store) NoteSentUpload(ctx context.Context, journal domain.UploadJournal) error {
	return s.noteSent(ctx, journal, `ON CONFLICT(identifier) DO UPDATE
		SET journal = excluded.journal, updated_at = excluded.updated_at`)
}

func (s *Store) noteSent(ctx context.Context, journal domain.UploadJournal, conflict string) error {
	encoded, err := json.Marshal(journal)
	if err != nil {
		return fmt.Errorf("encode sent upload: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO sent_uploads (identifier, journal, updated_at)
		VALUES (?, ?, ?) `+conflict, journal.Identifier, string(encoded), timeValue(s.now().UTC())) // #nosec G202 -- constant SQL
	if err != nil {
		return fmt.Errorf("note sent upload: %w", err)
	}
	return nil
}

// ForgetSentUpload implements ports.SentMemory.
func (s *Store) ForgetSentUpload(ctx context.Context, identifier string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sent_uploads WHERE identifier = ?`, identifier); err != nil {
		return fmt.Errorf("forget sent upload: %w", err)
	}
	return nil
}

// CommandUploads lists what commands have sent and nobody has seen in the items yet.
func (s *Store) CommandUploads(ctx context.Context) (journals []domain.UploadJournal, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT journal FROM sent_uploads ORDER BY identifier`)
	if err != nil {
		return nil, fmt.Errorf("list sent uploads: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var raw string
		var journal domain.UploadJournal
		if err := rows.Scan(&raw); err != nil {
			return nil, fmt.Errorf("read sent upload: %w", err)
		}
		if err := json.Unmarshal([]byte(raw), &journal); err != nil {
			return nil, fmt.Errorf("decode sent upload: %w", err)
		}
		journals = append(journals, journal)
	}
	return journals, rows.Err()
}

// ImportCommandUpload stores such an upload of another queue. What is known here about
// the same item stays.
func (s *Store) ImportCommandUpload(ctx context.Context, journal domain.UploadJournal) error {
	return s.noteSent(ctx, journal, `ON CONFLICT(identifier) DO NOTHING`)
}

// sendAnyway is the owner's word that the files of a name that is no job, but the item
// of a refusal or of a command's upload, may be sent again.
func (s *Store) sendAnyway(ctx context.Context, identifier string) error {
	refused := s.actOnRefusal(ctx, `DELETE FROM refused_uploads WHERE identifier = ?`, identifier)
	if refused != nil && !errors.Is(refused, domain.ErrJobNotFound) {
		return refused
	}
	sent := s.actOnRefusal(ctx, `DELETE FROM sent_uploads WHERE identifier = ?`, identifier)
	if errors.Is(sent, domain.ErrJobNotFound) {
		return refused
	}
	return sent
}
