package access

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

var errStore = errors.New("the database is locked")

// memorySessions behaves as the real store does.
type memorySessions struct {
	mu     sync.Mutex
	rows   []domain.SealedSession
	fail   error
	listed int
	woken  []string
	waits  int
	next   int
}

func (m *memorySessions) find(ref domain.SessionRef) int {
	return slices.IndexFunc(m.rows, func(s domain.SealedSession) bool { return s.ID == ref.ID && s.Owner == ref.Owner })
}

func (m *memorySessions) PutSession(_ context.Context, s domain.SealedSession) (domain.Session, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return domain.Session{}, false, m.fail
	}
	for i, old := range m.rows {
		if old.Owner == s.Owner && old.Site == s.Site && old.Name == s.Name {
			s.ID, s.CreatedAt, s.Revision = old.ID, old.CreatedAt, old.Revision+1
			m.rows[i] = s
			return s.Session, true, nil
		}
	}
	m.next++
	if s.ID == "" {
		s.ID = fmt.Sprintf("s%d", m.next)
	}
	m.rows = append(m.rows, s)
	return s.Session, false, nil
}

func (m *memorySessions) ListSessions(_ context.Context, owner domain.Owner) ([]domain.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listed++
	if m.fail != nil {
		return nil, m.fail
	}
	var found []domain.Session
	for _, s := range m.rows {
		if s.Owner == owner {
			found = append(found, s.Session)
		}
	}
	return found, nil
}

func (m *memorySessions) LoadSession(_ context.Context, ref domain.SessionRef) (domain.SealedSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return domain.SealedSession{}, m.fail
	}
	if i := m.find(ref); i >= 0 {
		return m.rows[i], nil
	}
	return domain.SealedSession{}, domain.ErrSessionNotFound
}

func (m *memorySessions) ChangeCookies(_ context.Context, ref domain.SessionRef, change domain.CookieChange) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	i := m.find(ref)
	switch {
	case i < 0:
		return domain.ErrSessionNotFound
	case m.rows[i].Import != change.Import || m.rows[i].Revision != change.Revision:
		return domain.ErrSessionChanged
	}
	m.rows[i].Secret, m.rows[i].ExpiresAt = change.Secret, change.ExpiresAt
	m.rows[i].Revision++
	return nil
}

func (m *memorySessions) SetSessionHealth(_ context.Context, ref domain.SessionRef, health domain.SessionHealth, usedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	i := m.find(ref)
	if i < 0 {
		return domain.ErrSessionNotFound
	}
	m.rows[i].Health = health
	if !usedAt.IsZero() {
		m.rows[i].UsedAt = usedAt
	}
	return nil
}

func (m *memorySessions) DeleteSession(_ context.Context, ref domain.SessionRef) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	i := m.find(ref)
	if i < 0 {
		return domain.ErrSessionNotFound
	}
	m.rows = slices.Delete(m.rows, i, i+1)
	return nil
}

func (m *memorySessions) WakeSessionJobs(_ context.Context, session domain.Session) (int, error) {
	m.woken = append(m.woken, session.Owner.String()+" "+session.Site)
	return m.waits, nil
}

func (m *memorySessions) health(id string) domain.SessionHealth {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.rows {
		if s.ID == id {
			return s.Health
		}
	}
	return domain.SessionHealth{Problem: "no such session"}
}

func (m *memorySessions) add(sessions ...domain.Session) {
	for _, s := range sessions {
		m.rows = append(m.rows, domain.SealedSession{Session: s})
	}
}

// memoryRules behaves as the real store does.
type memoryRules struct {
	all  domain.MembersRules
	fail error
	read int
}

func (m *memoryRules) MembersRules(context.Context) (domain.MembersRules, error) {
	m.read++
	return m.all, m.fail
}

func (m *memoryRules) SetMembersRule(_ context.Context, rule domain.MembersRule, proof *domain.Confirmation) error {
	if m.fail != nil {
		return m.fail
	}
	m.all.Rules = slices.DeleteFunc(m.all.Rules, func(r domain.MembersRule) bool { return r.Site == rule.Site && r.Channel == rule.Channel })
	if proof != nil {
		m.all.Confirmations = append(m.all.Confirmations, *proof)
		rule.Confirmation = proof.ID
	} else {
		for i, c := range m.all.Confirmations {
			if c.Scope == domain.ConfirmChannel && c.Site == rule.Site && c.Target == rule.Channel && c.WithdrawnAt.IsZero() {
				m.all.Confirmations[i].WithdrawnAt = rule.ChangedAt
			}
		}
	}
	m.all.Rules = append(m.all.Rules, rule)
	return nil
}

func (m *memoryRules) ConfirmVideo(_ context.Context, proof domain.Confirmation) error {
	if m.fail == nil {
		m.all.Confirmations = append(m.all.Confirmations, proof)
	}
	return m.fail
}

func (m *memoryRules) WithdrawConfirmation(_ context.Context, id string, at time.Time) (domain.Confirmation, error) {
	if m.fail != nil {
		return domain.Confirmation{}, m.fail
	}
	for i, c := range m.all.Confirmations {
		if c.ID == id && c.WithdrawnAt.IsZero() {
			m.all.Confirmations[i].WithdrawnAt = at
			return m.all.Confirmations[i], nil
		}
	}
	return domain.Confirmation{}, domain.ErrConfirmationNotFound
}

// plainBox stands for the encryption: readable by the test, but clearly marked.
type plainBox struct{ broken bool }

func (b plainBox) Seal(plain []byte) (string, error) {
	if b.broken {
		return "", errStore
	}
	return "sealed:" + string(plain), nil
}

func (b plainBox) Open(sealed string) ([]byte, error) {
	plain, ok := strings.CutPrefix(sealed, "sealed:")
	if !ok || b.broken {
		return nil, errors.New("secret authentication failed")
	}
	return []byte(plain), nil
}
