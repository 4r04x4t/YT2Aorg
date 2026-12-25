package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// MembersRules implements ports.MembersRuleStore.
func (s *Store) MembersRules(ctx context.Context) (domain.MembersRules, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return domain.MembersRules{}, fmt.Errorf("read members-only choices: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var all domain.MembersRules
	err = eachRow(ctx, tx, `SELECT site, channel_id, mode, COALESCE(confirmation_id, ''), changed_by, changed_at
		FROM members_rules ORDER BY site, channel_id`, func(row rowScanner) error {
		var rule domain.MembersRule
		var changed string
		if err := row.Scan(&rule.Site, &rule.Channel, &rule.Mode, &rule.Confirmation, &rule.ChangedBy, &changed); err != nil {
			return err
		}
		rule.ChangedAt, err = parseTime(changed)
		all.Rules = append(all.Rules, rule)
		return err
	})
	if err != nil {
		return domain.MembersRules{}, fmt.Errorf("read members-only choices: %w", err)
	}
	err = eachRow(ctx, tx, `SELECT `+confirmationColumns+` FROM publish_confirmations ORDER BY confirmed_at, id`,
		func(row rowScanner) error {
			c, err := scanConfirmation(row)
			all.Confirmations = append(all.Confirmations, c)
			return err
		})
	if err != nil {
		return domain.MembersRules{}, fmt.Errorf("read confirmations: %w", err)
	}
	return all, nil
}

const confirmationColumns = `id, scope, site, target, statement, language, user_id, user_name, interface,
	confirmed_at, withdrawn_at`

func scanConfirmation(row rowScanner) (domain.Confirmation, error) {
	var c domain.Confirmation
	var confirmed, withdrawn string
	if err := row.Scan(&c.ID, &c.Scope, &c.Site, &c.Target, &c.Statement, &c.Language, &c.UserID, &c.UserName,
		&c.Interface, &confirmed, &withdrawn); err != nil {
		return domain.Confirmation{}, err
	}
	var confirmedErr, withdrawnErr error
	c.ConfirmedAt, confirmedErr = parseTime(confirmed)
	c.WithdrawnAt, withdrawnErr = parseTime(withdrawn)
	return c, errors.Join(confirmedErr, withdrawnErr)
}

func eachRow(ctx context.Context, tx *sql.Tx, query string, scan func(rowScanner) error) error {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// SetMembersRule implements ports.MembersRuleStore.
func (s *Store) SetMembersRule(ctx context.Context, rule domain.MembersRule, proof *domain.Confirmation) error {
	publish := rule.Mode == domain.MembersPublish
	switch {
	case publish && (proof == nil || !proof.Covers(domain.ConfirmChannel, rule.Site, rule.Channel)):
		return errors.New("set members-only choice: publishing needs a confirmation for this channel")
	case !publish && proof != nil:
		return errors.New("set members-only choice: only publishing takes a confirmation")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("set members-only choice: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// An earlier confirmation ends with every change; a new one replaces it.
	if _, err := tx.ExecContext(ctx, `UPDATE publish_confirmations SET withdrawn_at = ?
		WHERE scope = 'channel' AND site = ? AND target = ? AND withdrawn_at = ''`,
		timeValue(s.now()), rule.Site, rule.Channel); err != nil {
		return fmt.Errorf("withdraw confirmation: %w", err)
	}
	var proofID any
	if proof != nil {
		if err := insertConfirmation(ctx, tx, *proof); err != nil {
			return err
		}
		proofID = proof.ID
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO members_rules (site, channel_id, mode, confirmation_id, changed_by, changed_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(site, channel_id) DO UPDATE SET mode = excluded.mode, confirmation_id = excluded.confirmation_id,
			changed_by = excluded.changed_by, changed_at = excluded.changed_at`,
		rule.Site, rule.Channel, rule.Mode, proofID, rule.ChangedBy, timeValue(rule.ChangedAt)); err != nil {
		return fmt.Errorf("set members-only choice: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("set members-only choice: commit: %w", err)
	}
	return nil
}

// ConfirmVideo implements ports.MembersRuleStore.
func (s *Store) ConfirmVideo(ctx context.Context, proof domain.Confirmation) error {
	if !proof.Covers(domain.ConfirmVideo, proof.Site, proof.Target) {
		return errors.New("confirm video: the confirmation is not complete")
	}
	return insertConfirmation(ctx, s.db, proof)
}

// WithdrawConfirmation implements ports.MembersRuleStore.
func (s *Store) WithdrawConfirmation(ctx context.Context, id string, at time.Time) (domain.Confirmation, error) {
	withdrawn, err := scanConfirmation(s.db.QueryRowContext(ctx, `UPDATE publish_confirmations SET withdrawn_at = ?
		WHERE id = ? AND withdrawn_at = '' RETURNING `+confirmationColumns, timeValue(at), id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Confirmation{}, domain.ErrConfirmationNotFound
	}
	if err != nil {
		return domain.Confirmation{}, fmt.Errorf("withdraw confirmation: %w", err)
	}
	return withdrawn, nil
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insertConfirmation(ctx context.Context, db execer, c domain.Confirmation) error {
	_, err := db.ExecContext(ctx, `INSERT INTO publish_confirmations
		(id, scope, site, target, statement, language, user_id, user_name, interface, confirmed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.Scope, c.Site, c.Target, c.Statement, c.Language, c.UserID, c.UserName, c.Interface, timeValue(c.ConfirmedAt))
	if err != nil {
		return fmt.Errorf("store confirmation: %w", err)
	}
	return nil
}
