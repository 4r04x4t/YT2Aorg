// Package budget implements the data cap (ports.DataBudget) with a small JSON
// file that counts the bytes transferred in the current day or month.
package budget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Period is the length of a data-cap period.
type Period string

// Supported periods.
const (
	Day   Period = "day"
	Month Period = "month"
)

// File is a data cap stored in a JSON file.
type File struct {
	path   string
	limit  int64
	period Period
	now    func() time.Time
	mu     sync.Mutex
}

// ResetAt returns the next UTC period boundary used by this cap.
func (f *File) ResetAt() time.Time {
	now := f.now().UTC()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if f.period == Month {
		start = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		return start.AddDate(0, 1, 0)
	}
	return start.AddDate(0, 0, 1)
}

// Option configures a File.
type Option func(*File)

// WithClock sets the time source (tests).
func WithClock(now func() time.Time) Option {
	return func(f *File) { f.now = now }
}

// New returns a data cap of limit bytes per period stored at path. A limit of
// 0 means no cap.
func New(path string, limit int64, period Period, opts ...Option) *File {
	f := &File{path: path, limit: limit, period: period, now: time.Now}
	for _, o := range opts {
		o(f)
	}
	return f
}

// usage is the file format.
type usage struct {
	Period string `json:"period"`
	Bytes  int64  `json:"bytes"`
}

// Remaining implements ports.DataBudget.
func (f *File) Remaining(ctx context.Context) (int64, bool, error) {
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	if f.limit <= 0 {
		return 0, false, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	u, err := f.load()
	if err != nil {
		return 0, true, err
	}
	return max(f.limit-u.Bytes, 0), true, nil
}

// Record implements ports.DataBudget. Negative values are ignored.
func (f *File) Record(ctx context.Context, n int64) error {
	_, err := f.record(ctx, n, false)
	return err
}

// RecordIfAvailable implements ports.DataBudget.
func (f *File) RecordIfAvailable(ctx context.Context, n int64) (bool, error) {
	return f.record(ctx, n, true)
}

func (f *File) record(ctx context.Context, n int64, checkLimit bool) (accepted bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if f.limit <= 0 || n <= 0 {
		return true, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	unlock, err := lockUsage(ctx, f.path)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	u, err := f.load()
	if err != nil {
		return false, err
	}
	if checkLimit && n > f.limit-u.Bytes {
		return false, nil
	}
	if n > math.MaxInt64-u.Bytes {
		u.Bytes = math.MaxInt64
	} else {
		u.Bytes += n
	}
	if err := f.save(u); err != nil {
		return false, err
	}
	return true, nil
}

// key names the current period, e.g. "2026-12" or "2026-12-10" (UTC).
func (f *File) key(t time.Time) string {
	if f.period == Day {
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01")
}

// load reads the usage of the current period; a missing file or an older
// period counts as zero.
func (f *File) load() (usage, error) {
	now := f.now().UTC()
	cur := usage{Period: f.key(now)}
	data, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return cur, nil
	}
	if err != nil {
		return usage{}, fmt.Errorf("read data cap usage: %w", err)
	}
	var decoded struct {
		Period *string `json:"period"`
		Bytes  *int64  `json:"bytes"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return usage{}, fmt.Errorf("read data cap usage %s: %w", f.path, err)
	}
	if decoded.Period == nil || decoded.Bytes == nil {
		return usage{}, fmt.Errorf("read data cap usage %s: missing period or byte count", f.path)
	}
	u := usage{Period: *decoded.Period, Bytes: *decoded.Bytes}
	if u.Bytes < 0 {
		return usage{}, fmt.Errorf("read data cap usage %s: negative byte count", f.path)
	}
	layout := "2006-01"
	if len(u.Period) == len("2006-01-02") {
		layout = "2006-01-02"
	}
	period, err := time.Parse(layout, u.Period)
	if err != nil {
		return usage{}, fmt.Errorf("read data cap usage %s: invalid period: %w", f.path, err)
	}
	if period.After(now) {
		return usage{}, fmt.Errorf("read data cap usage %s: period is in the future", f.path)
	}
	if u.Period != cur.Period {
		if len(u.Period) != len(cur.Period) && period.Year() == now.Year() && period.Month() == now.Month() {
			return usage{}, fmt.Errorf("read data cap usage %s: period changed within the current month", f.path)
		}
		return cur, nil
	}
	return u, nil
}

// save writes the usage atomically with owner-only permissions.
func (f *File) save(u usage) error {
	data, err := json.Marshal(u)
	if err != nil {
		return fmt.Errorf("encode data cap usage: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.path), ".usage-*.json")
	if err != nil {
		return fmt.Errorf("save data cap usage: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("save data cap usage: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("save data cap usage: %w", err)
	}
	if err := os.Rename(tmp.Name(), f.path); err != nil {
		return fmt.Errorf("save data cap usage: %w", err)
	}
	return nil
}
