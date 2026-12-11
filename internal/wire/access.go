package wire

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/adapters/sqlstore"
	"github.com/4r04x4t/YT2Aorg/internal/config"
	coreaccess "github.com/4r04x4t/YT2Aorg/internal/core/access"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

type accessService struct {
	store     *sqlstore.Store
	now       func() time.Time
	proxyTest func(context.Context, string) error
}

func (w *wiring) newAccessService(ctx context.Context, cfg config.Config, paths config.Paths) (*accessService, error) {
	store, err := w.openJobs(ctx, cfg, paths)
	if err != nil {
		return nil, err
	}
	return &accessService{store: store, now: w.sys.Now}, nil
}

func (s *accessService) SaveProxy(ctx context.Context, proxy domain.Proxy) error {
	if proxy.ID == "" {
		id, err := accessID()
		if err != nil {
			return err
		}
		proxy.ID = id
	}
	now := time.Now().UTC()
	if s.now != nil {
		now = s.now().UTC()
	}
	if proxy.CreatedAt.IsZero() {
		proxy.CreatedAt = now
	}
	return s.store.UpsertProxy(ctx, proxy)
}

func (s *accessService) TestProxy(ctx context.Context, id string, userID int64) error {
	proxy, err := s.store.GetProxy(ctx, id)
	if err != nil {
		return err
	}
	if proxy.UserID != userID || !proxy.Enabled {
		return domain.ErrAccessNotFound
	}
	probe := s.proxyTest
	if probe == nil {
		probe = probeProxy
	}
	return probe(ctx, proxy.URL)
}

func (s *accessService) ListProxies(ctx context.Context, filter domain.ProxyFilter) ([]domain.Proxy, error) {
	return s.store.ListProxies(ctx, filter)
}

func (s *accessService) RemoveProxy(ctx context.Context, id string, userID int64) error {
	return s.store.DeleteProxy(ctx, id, userID)
}

func (s *accessService) ImportSession(
	ctx context.Context,
	session domain.CookieSession,
	cookies []byte,
) (domain.CookieSession, error) {
	return (coreaccess.SessionImporter{Store: s.store, Now: s.now}).Import(ctx, session, cookies)
}

func (s *accessService) ListSessions(ctx context.Context, filter domain.SessionFilter) ([]domain.CookieSession, error) {
	return s.store.ListSessions(ctx, filter)
}

func (s *accessService) RemoveSession(ctx context.Context, id string, userID int64) error {
	return s.store.DeleteSession(ctx, id, userID)
}

func (s *accessService) RecoverLegacy(ctx context.Context, kind, id string, owner int64) error {
	return s.store.RecoverLegacyAccess(ctx, kind, id, owner)
}

func (s *accessService) Close() error {
	return s.store.Close()
}

func accessID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate access record ID: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func probeProxy(ctx context.Context, rawURL string) error {
	return probeProxyTarget(ctx, rawURL, "https://www.youtube.com/generate_204")
}

func probeProxyTarget(ctx context.Context, rawURL, target string) error {
	if err := domain.ValidateProxyURL(rawURL); err != nil {
		return errors.New("proxy test failed: invalid proxy URL")
	}
	proxyURL, err := url.Parse(rawURL)
	if err != nil {
		return errors.New("proxy test failed: invalid proxy URL")
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSHandshakeTimeout: 5 * time.Second}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("create proxy test request: %w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("proxy test failed: connection or request rejected")
	}
	if err := response.Body.Close(); err != nil {
		return errors.New("proxy test failed: could not close response")
	}
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("proxy test returned unexpected HTTP status %d", response.StatusCode)
	}
	return nil
}
