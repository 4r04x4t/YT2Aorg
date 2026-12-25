package sqlstore

import (
	"context"
	"fmt"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var _ ports.RouteStore = (*Store)(nil)

// RouteRests implements ports.RouteStore.
func (s *Store) RouteRests(ctx context.Context) ([]domain.RouteRest, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT route, site, not_before, strikes, updated_at FROM route_rests ORDER BY route, site`)
	if err != nil {
		return nil, fmt.Errorf("list route rests: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var rests []domain.RouteRest
	for rows.Next() {
		var rest domain.RouteRest
		var until, since string
		if err := rows.Scan(&rest.Route, &rest.Site, &until, &rest.Strikes, &since); err != nil {
			return nil, fmt.Errorf("list route rests: %w", err)
		}
		if rest.Until, err = parseTime(until); err == nil {
			rest.Since, err = parseTime(since)
		}
		if err != nil {
			return nil, fmt.Errorf("decode rest of %s: %w", rest.Route, err)
		}
		rests = append(rests, rest)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list route rests: %w", err)
	}
	return rests, nil
}

// SaveRouteRest implements ports.RouteStore.
func (s *Store) SaveRouteRest(ctx context.Context, rest domain.RouteRest) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO route_rests(route, site, not_before, strikes, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(route, site) DO UPDATE SET not_before = excluded.not_before, strikes = excluded.strikes, updated_at = excluded.updated_at`,
		rest.Route, rest.Site, timeValue(rest.Until.UTC()), rest.Strikes, timeValue(rest.Since.UTC())); err != nil {
		return fmt.Errorf("save rest of a route: %w", err)
	}
	return nil
}

// ForgetRouteRest implements ports.RouteStore.
func (s *Store) ForgetRouteRest(ctx context.Context, route, site string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM route_rests WHERE route = ? AND site = ?`, route, site); err != nil {
		return fmt.Errorf("forget rest of a route: %w", err)
	}
	return nil
}

// EndRouteRests implements ports.RouteStore.
func (s *Store) EndRouteRests(ctx context.Context, before time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM route_rests WHERE julianday(updated_at) < julianday(?)`, timeValue(before.UTC())); err != nil {
		return fmt.Errorf("end rests of routes: %w", err)
	}
	return nil
}

// SwitchedOffRoutes implements ports.RouteStore.
func (s *Store) SwitchedOffRoutes(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT route FROM route_switches ORDER BY route`)
	if err != nil {
		return nil, fmt.Errorf("list switched off routes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("list switched off routes: %w", err)
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// SwitchRoute implements ports.RouteStore.
func (s *Store) SwitchRoute(ctx context.Context, route string, on bool) error {
	query, args := `INSERT INTO route_switches(route, updated_at) VALUES (?, ?) ON CONFLICT(route) DO NOTHING`,
		[]any{route, timeValue(s.now().UTC())}
	if on {
		query, args = `DELETE FROM route_switches WHERE route = ?`, []any{route}
	}
	if _, err := s.db.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("switch a route: %w", err)
	}
	return nil
}
