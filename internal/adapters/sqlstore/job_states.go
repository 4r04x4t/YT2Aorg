package sqlstore

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var _ ports.JobStateReader = (*Store)(nil)

// JobStates implements ports.JobStateReader.
func (s *Store) JobStates(ctx context.Context, urls []string) (map[string]domain.JobState, error) {
	list, err := json.Marshal(append([]string{}, urls...))
	if err != nil {
		return nil, fmt.Errorf("read job states: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT url, state FROM jobs
		WHERE url IN (SELECT value FROM json_each(?)) ORDER BY julianday(created_at), rowid`, string(list))
	if err != nil {
		return nil, fmt.Errorf("read job states: %w", err)
	}
	defer func() { _ = rows.Close() }()
	states := map[string]domain.JobState{}
	for rows.Next() {
		var url, state string
		if err := rows.Scan(&url, &state); err != nil {
			return nil, fmt.Errorf("read job states: %w", err)
		}
		states[url] = domain.JobState(state)
	}
	return states, rows.Err()
}
