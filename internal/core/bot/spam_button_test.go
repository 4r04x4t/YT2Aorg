package bot

import (
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// One tap on a button would send the refused upload again, although the notice
// says not to. /retry stays for the time when archive.org has allowed it.
func TestSpamNoticeHasNoRetryButton(t *testing.T) {
	t.Parallel()

	bot, _, _ := newTestBot(t)
	job := domain.Job{ID: "job-1", State: domain.JobBlocked, ErrorKind: app.ArchiveSpamKind}
	if buttons := bot.retryButtons("en", job); buttons != nil {
		t.Errorf("buttons = %v, want none", buttons)
	}
}
