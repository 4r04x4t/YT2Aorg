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

// What a command has sent is in the job list, where the server and the next command look.
func TestSentMemoryIsInTheJobList(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "new", "jobs.sqlite")
	journal := domain.UploadJournal{Identifier: "item"}.Announce(domain.SentFile{Name: "a.webm"}).HandOver()
	if err := (sentMemory{refusalMemory{path}}).NoteSentUpload(t.Context(), journal); err != nil {
		t.Fatal(err)
	}
	memory := sentMemory{refusalMemory{path}} // of another process
	if sent, err := memory.SentUploads(t.Context(), "item", "job"); err != nil || len(sent) != 1 || !sent[0].Journal.SentWhole() {
		t.Fatalf("sent = %+v, %v", sent, err)
	}
	if err := memory.ForgetSentUpload(t.Context(), "item"); err != nil {
		t.Fatal(err)
	}
	if sent, err := memory.SentUploads(t.Context(), "item", ""); err != nil || len(sent) != 0 {
		t.Errorf("left = %+v, %v", sent, err)
	}
}
