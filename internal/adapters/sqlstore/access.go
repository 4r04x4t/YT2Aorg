package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

const (
	proxyColumns   = `id, label, secret, site, channel_id, user_id, enabled, failures, cooldown_until, created_at, updated_at`
	sessionColumns = `id, name, site, channel_id, user_id, secret, age_verified, member, proxy_id, expires_at, created_at, updated_at, cooldown_until`
	maxCookieFile  = 1 << 20
	maxProxyURL    = 4096
	maxAccessRows  = 200
)

// UpsertProxy encrypts the proxy URL before storing it.
func (s *Store) UpsertProxy(ctx context.Context, proxy domain.Proxy) error {
	if strings.TrimSpace(proxy.ID) == "" || strings.TrimSpace(proxy.Label) == "" ||
		!domain.ValidAccessOwner(proxy.UserID) || proxy.URL == "" || len(proxy.URL) > maxProxyURL {
		return errors.New("upsert proxy: id, label, user and a bounded URL are required")
	}
	if err := domain.ValidateProxyURL(proxy.URL); err != nil {
		return errors.New("upsert proxy: invalid URL")
	}
	if proxy.Site != "" {
		site, err := domain.NormalizeAccessSite(proxy.Site)
		if err != nil {
			return fmt.Errorf("upsert proxy: %w", err)
		}
		proxy.Site = site
	}
	box, err := s.accessBox()
	if err != nil {
		return err
	}
	secret, err := box.Seal([]byte(proxy.URL))
	if err != nil {
		return fmt.Errorf("encrypt proxy credentials: %w", err)
	}
	now := s.now().UTC()
	created := proxy.CreatedAt
	if created.IsZero() {
		created = now
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO proxies (`+proxyColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			label = excluded.label, secret = excluded.secret, site = excluded.site,
			channel_id = excluded.channel_id, enabled = excluded.enabled,
			failures = excluded.failures, cooldown_until = excluded.cooldown_until,
			updated_at = excluded.updated_at
		WHERE proxies.user_id = excluded.user_id`,
		proxy.ID, proxy.Label, secret, proxy.Site, proxy.ChannelID, proxy.UserID,
		boolValue(proxy.Enabled), proxy.Failures, timeValue(proxy.CooldownUntil),
		timeValue(created), timeValue(now))
	if err != nil {
		return fmt.Errorf("upsert proxy: %w", err)
	}
	if count, err := result.RowsAffected(); err != nil {
		return fmt.Errorf("upsert proxy: check owner: %w", err)
	} else if count == 0 {
		return fmt.Errorf("%w: proxy", domain.ErrAccessNotFound)
	}
	return nil
}

// GetProxy returns and decrypts one proxy.
func (s *Store) GetProxy(ctx context.Context, id string) (domain.Proxy, error) {
	box, err := s.accessBox()
	if err != nil {
		return domain.Proxy{}, err
	}
	proxy, err := scanProxy(s.db.QueryRowContext(ctx,
		`SELECT `+proxyColumns+` FROM proxies WHERE id = ?`, id), box)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Proxy{}, fmt.Errorf("%w: proxy", domain.ErrAccessNotFound)
	}
	if err != nil {
		return domain.Proxy{}, fmt.Errorf("get proxy: %w", err)
	}
	return proxy, nil
}

// ListProxies returns at most 200 matching proxies, with decrypted URLs for
// runtime selection. User-facing views must redact URL before display.
func (s *Store) ListProxies(ctx context.Context, filter domain.ProxyFilter) ([]domain.Proxy, error) {
	query := `SELECT ` + proxyColumns + ` FROM proxies WHERE 1 = 1`
	var args []any
	if filter.UserID != 0 {
		query += ` AND user_id = ?`
		args = append(args, filter.UserID)
	} else {
		query += ` AND user_id != ?`
		args = append(args, domain.LegacyAccessOwner)
	}
	if filter.Site != "" {
		query += ` AND (site = '' OR site = ?)`
		args = append(args, filter.Site)
	}
	if filter.ChannelID != "" {
		query += ` AND (channel_id = '' OR channel_id = ?)`
		args = append(args, filter.ChannelID)
	}
	query += ` ORDER BY created_at, id LIMIT ?`
	args = append(args, maxAccessRows)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list proxies: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var box ports.SecretBox
	proxies := make([]domain.Proxy, 0)
	for rows.Next() {
		if box == nil {
			box, err = s.accessBox()
			if err != nil {
				return nil, err
			}
		}
		proxy, err := scanProxy(rows, box)
		if err != nil {
			return nil, fmt.Errorf("list proxies: %w", err)
		}
		proxies = append(proxies, proxy)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list proxies: %w", err)
	}
	return proxies, nil
}

// DeleteProxy removes a proxy owned by userID. A zero userID is reserved for
// an administrator operation after authorization has been checked.
func (s *Store) DeleteProxy(ctx context.Context, id string, userID int64) error {
	return deleteAccessRow(ctx, s.db, "proxies", id, userID)
}

// SetProxyHealth updates failure tracking without replacing the encrypted URL.
func (s *Store) SetProxyHealth(
	ctx context.Context,
	id string,
	userID int64,
	cooldownUntil time.Time,
) error {
	if id == "" || !domain.ValidAccessOwner(userID) {
		return errors.New("set proxy health: id and owner are required")
	}
	result, err := s.db.ExecContext(ctx, `UPDATE proxies SET failures = failures + 1, cooldown_until = ?, updated_at = ?
		WHERE id = ? AND user_id = ?`,
		timeValue(cooldownUntil), timeValue(s.now().UTC()), id, userID)
	if err != nil {
		return fmt.Errorf("set proxy health: %w", err)
	}
	if count, err := result.RowsAffected(); err != nil {
		return fmt.Errorf("set proxy health: check owner: %w", err)
	} else if count == 0 {
		return domain.ErrAccessNotFound
	}
	return nil
}

// UpsertSession encrypts Netscape cookies before storing them.
func (s *Store) UpsertSession(ctx context.Context, session domain.CookieSession) error {
	if strings.TrimSpace(session.ID) == "" || strings.TrimSpace(session.Name) == "" ||
		strings.TrimSpace(session.Site) == "" || !domain.ValidAccessOwner(session.UserID) ||
		len(session.Cookies) == 0 || len(session.Cookies) > maxCookieFile {
		return errors.New("upsert cookie session: id, name, site, user and bounded cookies are required")
	}
	site, err := domain.NormalizeAccessSite(session.Site)
	if err != nil {
		return fmt.Errorf("upsert cookie session: %w", err)
	}
	session.Site = site
	box, err := s.accessBox()
	if err != nil {
		return err
	}
	secret, err := box.Seal(session.Cookies)
	if err != nil {
		return fmt.Errorf("encrypt cookie session: %w", err)
	}
	now := s.now().UTC()
	created := session.CreatedAt
	if created.IsZero() {
		created = now
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO cookie_sessions (`+sessionColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name, site = excluded.site, channel_id = excluded.channel_id,
			secret = excluded.secret, age_verified = excluded.age_verified, member = excluded.member,
			proxy_id = excluded.proxy_id, expires_at = excluded.expires_at,
			updated_at = excluded.updated_at
		WHERE cookie_sessions.user_id = excluded.user_id`,
		session.ID, session.Name, session.Site, session.ChannelID, session.UserID, secret,
		boolValue(session.AgeVerified), boolValue(session.Member), session.ProxyID,
		timeValue(session.ExpiresAt), timeValue(created), timeValue(now), timeValue(session.CooldownUntil))
	if err != nil {
		return fmt.Errorf("upsert cookie session: %w", err)
	}
	if count, err := result.RowsAffected(); err != nil {
		return fmt.Errorf("upsert cookie session: check owner: %w", err)
	} else if count == 0 {
		return fmt.Errorf("%w: session", domain.ErrAccessNotFound)
	}
	return nil
}

// GetSession returns and decrypts one cookie session.
func (s *Store) GetSession(ctx context.Context, id string) (domain.CookieSession, error) {
	box, err := s.accessBox()
	if err != nil {
		return domain.CookieSession{}, err
	}
	session, err := scanSession(s.db.QueryRowContext(ctx,
		`SELECT `+sessionColumns+` FROM cookie_sessions WHERE id = ?`, id), box)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.CookieSession{}, fmt.Errorf("%w: session", domain.ErrAccessNotFound)
	}
	if err != nil {
		return domain.CookieSession{}, fmt.Errorf("get cookie session: %w", err)
	}
	return session, nil
}

// SetSessionHealth persists a cooldown without changing the encrypted cookies.
func (s *Store) SetSessionHealth(ctx context.Context, id string, userID int64, cooldownUntil time.Time) error {
	if id == "" || !domain.ValidAccessOwner(userID) {
		return errors.New("set session health: id and owner are required")
	}
	result, err := s.db.ExecContext(ctx, `UPDATE cookie_sessions SET cooldown_until = ?, updated_at = ?
		WHERE id = ? AND user_id = ?`, timeValue(cooldownUntil), timeValue(s.now().UTC()), id, userID)
	if err != nil {
		return fmt.Errorf("set session health: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("set session health: check owner: %w", err)
	}
	if count == 0 {
		return domain.ErrAccessNotFound
	}
	return nil
}

// ListSessions returns at most 200 matching sessions.
func (s *Store) ListSessions(ctx context.Context, filter domain.SessionFilter) ([]domain.CookieSession, error) {
	query := `SELECT ` + sessionColumns + ` FROM cookie_sessions WHERE 1 = 1`
	var args []any
	if filter.UserID != 0 {
		query += ` AND user_id = ?`
		args = append(args, filter.UserID)
	} else {
		query += ` AND user_id != ?`
		args = append(args, domain.LegacyAccessOwner)
	}
	if filter.Site != "" {
		query += ` AND site = ?`
		args = append(args, filter.Site)
	}
	if filter.ChannelID != "" {
		query += ` AND (channel_id = '' OR channel_id = ?)`
		args = append(args, filter.ChannelID)
	}
	query += ` ORDER BY created_at, id LIMIT ?`
	args = append(args, maxAccessRows)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list cookie sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var box ports.SecretBox
	sessions := make([]domain.CookieSession, 0)
	for rows.Next() {
		if box == nil {
			box, err = s.accessBox()
			if err != nil {
				return nil, err
			}
		}
		session, err := scanSession(rows, box)
		if err != nil {
			return nil, fmt.Errorf("list cookie sessions: %w", err)
		}
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list cookie sessions: %w", err)
	}
	return sessions, nil
}

// DeleteSession removes a cookie session owned by userID.
func (s *Store) DeleteSession(ctx context.Context, id string, userID int64) error {
	return deleteAccessRow(ctx, s.db, "cookie_sessions", id, userID)
}

// RecoverLegacyAccess assigns an ambiguous legacy record to its confirmed owner.
func (s *Store) RecoverLegacyAccess(ctx context.Context, kind, id string, owner int64) error {
	if id == "" || (owner != domain.LocalAccessOwner && owner != 1) {
		return errors.New("recover access: record ID and original owner are required")
	}
	var query string
	switch kind {
	case "proxy":
		query = `UPDATE proxies SET user_id = ? WHERE id = ? AND user_id = ?`
	case "session":
		query = `UPDATE cookie_sessions SET user_id = ? WHERE id = ? AND user_id = ?`
	default:
		return errors.New("recover access: invalid record kind")
	}
	result, err := s.db.ExecContext(ctx, query, owner, id, domain.LegacyAccessOwner)
	if err != nil {
		return fmt.Errorf("recover access: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("recover access: %w", err)
	}
	if count == 0 {
		return domain.ErrAccessNotFound
	}
	return nil
}

func (s *Store) accessBox() (ports.SecretBox, error) {
	if s.secretBox == nil {
		return nil, errors.New("access store requires an encryption key")
	}
	return s.secretBox, nil
}

func scanProxy(row rowScanner, box ports.SecretBox) (domain.Proxy, error) {
	var proxy domain.Proxy
	var secret, cooldown, created, updated string
	var enabled int
	err := row.Scan(&proxy.ID, &proxy.Label, &secret, &proxy.Site, &proxy.ChannelID,
		&proxy.UserID, &enabled, &proxy.Failures, &cooldown, &created, &updated)
	if err != nil {
		return domain.Proxy{}, err
	}
	plain, err := box.Open(secret)
	if err != nil {
		return domain.Proxy{}, fmt.Errorf("decrypt proxy credentials: %w", err)
	}
	proxy.URL = string(plain)
	proxy.Enabled = enabled != 0
	if proxy.CooldownUntil, err = parseOptionalTime(cooldown); err != nil {
		return domain.Proxy{}, err
	}
	if proxy.CreatedAt, err = parseTime(created); err != nil {
		return domain.Proxy{}, err
	}
	if proxy.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Proxy{}, err
	}
	return proxy, nil
}

func scanSession(row rowScanner, box ports.SecretBox) (domain.CookieSession, error) {
	var session domain.CookieSession
	var secret, expires, created, updated, cooldown string
	var ageVerified, member int
	err := row.Scan(&session.ID, &session.Name, &session.Site, &session.ChannelID,
		&session.UserID, &secret, &ageVerified, &member, &session.ProxyID,
		&expires, &created, &updated, &cooldown)
	if err != nil {
		return domain.CookieSession{}, err
	}
	plain, err := box.Open(secret)
	if err != nil {
		return domain.CookieSession{}, fmt.Errorf("decrypt cookie session: %w", err)
	}
	session.Cookies = plain
	session.AgeVerified = ageVerified != 0
	session.Member = member != 0
	if session.ExpiresAt, err = parseOptionalTime(expires); err != nil {
		return domain.CookieSession{}, err
	}
	if session.CooldownUntil, err = parseOptionalTime(cooldown); err != nil {
		return domain.CookieSession{}, err
	}
	if session.CreatedAt, err = parseTime(created); err != nil {
		return domain.CookieSession{}, err
	}
	if session.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.CookieSession{}, err
	}
	return session, nil
}

func deleteAccessRow(ctx context.Context, db *sql.DB, table, id string, userID int64) error {
	var query string
	switch table {
	case "proxies":
		query = `DELETE FROM proxies WHERE id = ?`
		if userID != 0 {
			query = `DELETE FROM proxies WHERE id = ? AND user_id = ?`
		}
	case "cookie_sessions":
		query = `DELETE FROM cookie_sessions WHERE id = ?`
		if userID != 0 {
			query = `DELETE FROM cookie_sessions WHERE id = ? AND user_id = ?`
		}
	default:
		return errors.New("delete access record: invalid table")
	}
	var result sql.Result
	var err error
	if userID != 0 {
		result, err = db.ExecContext(ctx, query, id, userID)
	} else {
		result, err = db.ExecContext(ctx, query, id)
	}
	if err != nil {
		return fmt.Errorf("delete access record: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete access record: %w", err)
	}
	if count == 0 {
		return domain.ErrAccessNotFound
	}
	return nil
}

func parseOptionalTime(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	return parseTime(raw)
}

var _ ports.AccessStore = (*Store)(nil)
