package disk

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

var _ ports.DiskSpace = Space{}

func TestFreeReportsSpaceOfExistingDirectory(t *testing.T) {
	tests := []struct {
		name string
		free func(string) (uint64, error)
	}{
		{name: "Free", free: Free},
		{name: "Space.Free", free: Space{}.Free},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.free(t.TempDir())
			if err != nil {
				t.Fatalf("error = %v", err)
			}
			if got == 0 {
				t.Fatalf("free = 0, want > 0 for a writable temp directory")
			}
		})
	}
}

func TestFreeErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	tests := []struct {
		name    string
		dir     string
		wantErr error
	}{
		{name: "empty path", dir: "", wantErr: ErrEmptyPath},
		{name: "missing directory", dir: missing, wantErr: os.ErrNotExist},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Free(tt.dir)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Free(%q) error = %v, want %v", tt.dir, err, tt.wantErr)
			}
		})
	}
}

func TestMulSaturating(t *testing.T) {
	tests := []struct {
		name       string
		blocks, sz uint64
		want       uint64
	}{
		{name: "zero", blocks: 0, sz: 4096, want: 0},
		{name: "normal", blocks: 10, sz: 4096, want: 40960},
		{name: "overflow saturates", blocks: math.MaxUint64 / 2, sz: 4, want: math.MaxUint64},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mulSaturating(tt.blocks, tt.sz); got != tt.want {
				t.Fatalf("mulSaturating(%d, %d) = %d, want %d", tt.blocks, tt.sz, got, tt.want)
			}
		})
	}
}

func TestNonNegative(t *testing.T) {
	tests := []struct {
		in   int64
		want uint64
	}{
		{in: -5, want: 0},
		{in: 0, want: 0},
		{in: 7, want: 7},
	}
	for _, tt := range tests {
		if got := nonNegative(tt.in); got != tt.want {
			t.Fatalf("nonNegative(%d) = %d, want %d", tt.in, got, tt.want)
		}
	}
}
