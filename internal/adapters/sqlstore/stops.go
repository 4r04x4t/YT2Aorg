package sqlstore

import (
	"context"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

// CountStops implements ports.StopCounter.
func (s *Store) CountStops(ctx context.Context, filter domain.JobFilter) ([]domain.StopCount, error) {
	conditions, args := jobConditions(filter)
	// #nosec G202 -- conditions hold placeholders only, values stay parameterized
	rows, err := s.db.QueryContext(ctx, `SELECT state, error_kind, COUNT(*),
			CASE WHEN state = 'queued' THEN MIN(not_before) ELSE '' END
		FROM jobs WHERE error_kind <> '' AND (state IN ('blocked', 'failed')
			OR (state = 'queued' AND not_before <> '' AND julianday(not_before) > julianday(?)))`+conditions+`
		GROUP BY state, error_kind ORDER BY COUNT(*) DESC, state, error_kind`,
		append([]any{timeValue(s.now().UTC())}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("count stopped jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var stops []domain.StopCount
	for rows.Next() {
		var stop domain.StopCount
		var next string
		if err := rows.Scan(&stop.State, &stop.Kind, &stop.Count, &next); err != nil {
			return nil, fmt.Errorf("count stopped jobs: %w", err)
		}
		if stop.NextAt, err = parseTime(next); err != nil {
			return nil, fmt.Errorf("count stopped jobs: %w", err)
		}
		stops = append(stops, stop)
	}
	return stops, rows.Err()
}

var _ ports.StopCounter = (*Store)(nil)
