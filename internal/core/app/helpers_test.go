package app

import (
	"errors"
	"testing"
)

// wantErr checks an error; want nil means that there must be none.
func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: err = %v, want %v", what, err, want)
	}
}

// wantEqual compares two values.
func wantEqual[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

// second and third return the error of a call with several results.
func second[T any](_ T, err error) error { return err }

func third[A, B any](_ A, _ B, err error) error { return err }
