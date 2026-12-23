package ytdlp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWhileBusy(t *testing.T) {
	t.Parallel()
	errBusy, errOther := errors.New("busy"), errors.New("other")
	busy := func(err error) bool { return errors.Is(err, errBusy) }
	for name, tc := range map[string]struct {
		answers []error // the last one is repeated
		limit   time.Duration
		want    error
		calls   int // 0: more than one
	}{
		"free at once":    {answers: []error{nil}, limit: time.Minute, calls: 1},
		"free after two":  {answers: []error{errBusy, errBusy, nil}, limit: time.Minute, calls: 3},
		"another problem": {answers: []error{errOther}, limit: time.Minute, want: errOther, calls: 1},
		"never free":      {answers: []error{errBusy}, limit: 10 * time.Millisecond, want: errBusy},
	} {
		calls := 0
		err := whileBusy(func() error {
			calls++
			return tc.answers[min(calls, len(tc.answers))-1]
		}, busy, tc.limit)
		if !errors.Is(err, tc.want) || tc.calls != 0 && calls != tc.calls || tc.calls == 0 && calls < 2 {
			t.Errorf("%s: %d calls, error = %v", name, calls, err)
		}
	}
}

func TestMoveFile(t *testing.T) {
	t.Parallel()
	from, to := filepath.Join(t.TempDir(), "from"), filepath.Join(t.TempDir(), "to")
	if err := moveFile(from, to); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: error = %v", err)
	}
	if err := os.WriteFile(from, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := moveFile(from, to); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(to); err != nil || string(data) != "media" { //nolint:gosec // G304: the test's own file
		t.Errorf("moved file = %q, %v", data, err)
	}
}
