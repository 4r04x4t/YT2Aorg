package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const sessionColumns = `id, user_id, name, site, age_verified, member, channels, expires_at,
	problem, failures, cooldown_until, created_at, updated_at, used_at`

var (
	_ ports.SessionStore     = (*Store)(nil)
	_ ports.SessionWaiters   = (*Store)(nil)
	_ ports.MembersRuleStore = (*Store)(nil)
)

// PutSession implements ports.SessionStore.
func (s *Store) PutSession(ctx context.Context, session domain.SealedSession) (domain.Session, bool, error) {
	userID, known := session.Owner.ID()
	if !known || session.Name == "" || session.Site == "" || session.Secret == "" || session.Import == "" {
		return domain.Session{}, false, errors.New("put login session: owner, name, site, cookies and import are required")
	}
	channels, err := json.Marshal(append([]string{}, session.Channels...))
	if err != nil {
		return domain.Session{}, false, fmt.Errorf("put login session: %w", err)
	}
	id, err := newID()
	if err != nil {
		return domain.Session{}, false, err
	}
	now := timeValue(s.now())
	row := s.db.QueryRowContext(ctx, `INSERT INTO cookie_sessions
			(id, user_id, name, site, secret, import_id, age_verified, member, channels, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, site, name) DO UPDATE SET
			secret = excluded.secret, import_id = excluded.import_id, revision = revision + 1,
			age_verified = excluded.age_verified, member = excluded.member, channels = excluded.channels,
			channel_id = '', proxy_id = '', expires_at = excluded.expires_at,
			problem = '', failures = 0, cooldown_until = '', updated_at = excluded.updated_at
		RETURNING `+sessionColumns,
		id, userID, session.Name, session.Site, session.Secret, session.Import,
		boolValue(session.AgeVerified), boolValue(session.Member), string(channels), timeValue(session.ExpiresAt), now, now)
	stored, err := scanSession(row)
	if err != nil {
		return domain.Session{}, false, fmt.Errorf("put login session: %w", err)
	}
	return stored, stored.ID != id, nil
}

// ListSessions implements ports.SessionStore.
func (s *Store) ListSessions(ctx context.Context, owner domain.Owner) ([]domain.Session, error) {
	userID, known := owner.ID()
	if !known {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionColumns+` FROM cookie_sessions
		WHERE user_id = ? ORDER BY site, name, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list login sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var sessions []domain.Session
	for rows.Next() {
		session, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("list login sessions: %w", err)
		}
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list login sessions: %w", err)
	}
	return sessions, nil
}

// LoadSession implements ports.SessionStore.
func (s *Store) LoadSession(ctx context.Context, ref domain.SessionRef) (domain.SealedSession, error) {
	userID, known := ref.Owner.ID()
	if !known {
		return domain.SealedSession{}, domain.ErrSessionNotFound
	}
	var sealed domain.SealedSession
	session, err := scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionColumns+`, secret, import_id, revision
		FROM cookie_sessions WHERE id = ? AND user_id = ?`, ref.ID, userID),
		&sealed.Secret, &sealed.Import, &sealed.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.SealedSession{}, domain.ErrSessionNotFound
	}
	if err != nil {
		return domain.SealedSession{}, fmt.Errorf("load login session: %w", err)
	}
	sealed.Session = session
	return sealed, nil
}

// ChangeCookies implements ports.SessionStore.
func (s *Store) ChangeCookies(ctx context.Context, ref domain.SessionRef, change domain.CookieChange) error {
	err := s.changeSession(ctx, "renew login session", ref, `secret = ?, expires_at = ?, revision = revision + 1
		WHERE import_id = ? AND revision = ?`, change.Secret, timeValue(change.ExpiresAt), change.Import, change.Revision)
	if !errors.Is(err, domain.ErrSessionNotFound) {
		return err
	}
	if _, loadErr := s.LoadSession(ctx, ref); loadErr != nil {
		return loadErr
	}
	return domain.ErrSessionChanged
}

// SetSessionHealth implements ports.SessionStore.
func (s *Store) SetSessionHealth(
	ctx context.Context,
	ref domain.SessionRef,
	health domain.SessionHealth,
	usedAt time.Time,
) error {
	return s.changeSession(ctx, "note health of login session", ref, `problem = ?, failures = ?, cooldown_until = ?,
		used_at = CASE WHEN ? = '' THEN used_at ELSE ? END WHERE 1 = 1`,
		health.Problem, health.Failures, timeValue(health.RestUntil), timeValue(usedAt), timeValue(usedAt))
}

// DeleteSession implements ports.SessionStore.
func (s *Store) DeleteSession(ctx context.Context, ref domain.SessionRef) error {
	userID, known := ref.Owner.ID()
	if !known {
		return domain.ErrSessionNotFound
	}
	result, err := s.db.ExecContext(ctx, `DELETE FROM cookie_sessions WHERE id = ? AND user_id = ?`, ref.ID, userID)
	if err != nil {
		return fmt.Errorf("delete login session: %w", err)
	}
	return requireRows("delete login session", result, domain.ErrSessionNotFound)
}

// changeSession updates one session of its owner. change is a constant of this
// file: the assignments and a WHERE clause.
func (s *Store) changeSession(ctx context.Context, operation string, ref domain.SessionRef, change string, args ...any) error {
	userID, known := ref.Owner.ID()
	if !known {
		return domain.ErrSessionNotFound
	}
	// #nosec G202 -- change is a constant, all values are parameters
	result, err := s.db.ExecContext(ctx, `UPDATE cookie_sessions SET `+change+` AND id = ? AND user_id = ?`,
		append(args, ref.ID, userID)...)
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return requireRows(operation, result, domain.ErrSessionNotFound)
}

func scanSession(row rowScanner, more ...any) (domain.Session, error) {
	var (
		session                                   domain.Session
		userID                                    int64
		channels, expires, rest, created, updated string
		used                                      string
	)
	fields := []any{&session.ID, &userID, &session.Name, &session.Site, &session.AgeVerified, &session.Member, &channels,
		&expires, &session.Health.Problem, &session.Health.Failures, &rest, &created, &updated, &used}
	if err := row.Scan(append(fields, more...)...); err != nil {
		return domain.Session{}, err
	}
	session.Owner = domain.OwnerOf(userID)
	if err := json.Unmarshal([]byte(channels), &session.Channels); err != nil {
		return domain.Session{}, fmt.Errorf("decode channels of login session %s: %w", session.ID, err)
	}
	for raw, target := range map[*string]*time.Time{
		&expires: &session.ExpiresAt, &rest: &session.Health.RestUntil,
		&created: &session.CreatedAt, &updated: &session.UpdatedAt, &used: &session.UsedAt,
	} {
		parsed, err := parseTime(*raw)
		if err != nil {
			return domain.Session{}, fmt.Errorf("decode time of login session %s: %w", session.ID, err)
		}
		*target = parsed
	}
	return session, nil
}

// WakeSessionJobs implements ports.SessionWaiters.
func (s *Store) WakeSessionJobs(ctx context.Context, session domain.Session) (int, error) {
	userID, known := session.Owner.ID()
	if !known {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("wake waiting jobs: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	waiting, err := waitingJobs(ctx, tx, userID, session)
	if err != nil {
		return 0, err
	}
	for _, id := range waiting {
		if _, err := tx.ExecContext(ctx, `UPDATE jobs SET state = 'queued', attempts = 0, not_before = '',
			error_kind = '', error_message = '', updated_at = ?, finished_at = '' WHERE id = ?`, timeValue(s.now()), id); err != nil {
			return 0, fmt.Errorf("wake waiting job: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("wake waiting jobs: commit: %w", err)
	}
	return len(waiting), nil
}

func waitingJobs(ctx context.Context, tx *sql.Tx, userID int64, session domain.Session) (ids []string, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, url, error_kind FROM jobs AS waiting WHERE user_id = ? AND (
			state = 'queued' AND error_kind = 'session_rests' OR
			state = 'needs_session' AND NOT EXISTS (
				SELECT 1 FROM jobs WHERE url = waiting.url AND state IN `+unfinishedStates+`))`, userID)
	if err != nil {
		return nil, fmt.Errorf("list waiting jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, link, kind string
		if err := rows.Scan(&id, &link, &kind); err != nil {
			return nil, fmt.Errorf("list waiting jobs: %w", err)
		}
		if kind == "session_age" && !session.AgeVerified || kind == "session_member" && !session.Member {
			continue // it would only ask for the right login again
		}
		if parsed, err := url.Parse(link); err == nil {
			if host, err := domain.NormalizeSite(parsed.Hostname()); err == nil && domain.SiteCovers(session.Site, host) {
				ids = append(ids, id)
			}
		}
	}
	return ids, rows.Err()
}
