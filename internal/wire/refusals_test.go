package wire

import (
	"path/filepath"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// `yt2aorg archive` asks before the queue may have any database.
func TestRefusalMemoryMakesItsDatabase(t *testing.T) {
	t.Parallel()
	memory := refusalMemory{path: filepath.Join(t.TempDir(), "new", "jobs.sqlite")}
	if _, found, err := memory.Refusal(t.Context(), "item"); found || err != nil {
		t.Fatalf("found = %t, %v", found, err)
	}
	want := domain.Refusal{Identifier: "item", Spam: true, Message: "spam"}
	if err := memory.RememberRefusal(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	if got, found, err := memory.Refusal(t.Context(), "item"); !found || err != nil || got != want {
		t.Errorf("refusal = %+v, %t, %v", got, found, err)
	}
}
