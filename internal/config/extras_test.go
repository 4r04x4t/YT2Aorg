package config

import (
	"errors"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestExtrasAreOffByDefault(t *testing.T) {
	cfg, _, err := Load(writeConfig(t, "collection: x\n", 0o600))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CommentOptions().Enabled() || cfg.ChatMode().Enabled() {
		t.Errorf("an old configuration archives extras: %+v, %s", cfg.CommentOptions(), cfg.ChatMode())
	}
	if cfg.ExtrasTimeout.Std() != 30*time.Minute || cfg.CommentOptions().MaxBytes != domain.DefaultCommentBytes {
		t.Errorf("limits = %s, %+v", cfg.ExtrasTimeout.Std(), cfg.CommentOptions())
	}
}

func TestLoadExtras(t *testing.T) {
	cfg, _, err := Load(writeConfig(t, "comments: top\ncomments_limit: 70\ncomments_max_size: 2MB\nchat: messages+avatars\nextras_timeout: 5m\n", 0o600))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.CommentOptions(); got != (domain.CommentOptions{Mode: domain.CommentsTop, Limit: 70, MaxBytes: 2_000_000}) {
		t.Errorf("comments = %+v", got)
	}
	if cfg.ChatMode() != domain.ChatMessagesAndAvatars || cfg.ExtrasTimeout.Std() != 5*time.Minute {
		t.Errorf("chat = %s, timeout = %s", cfg.ChatMode(), cfg.ExtrasTimeout.Std())
	}
	// "off" is a boolean in older YAML and must stay the word it is here.
	if cfg, _, err := Load(writeConfig(t, "comments: off\nchat: off\n", 0o600)); err != nil || cfg.Comments != "off" || cfg.Chat != "off" {
		t.Errorf("off = %q, %q, %v", cfg.Comments, cfg.Chat, err)
	}
	for _, bad := range []string{"comments: some", "comments_limit: -1", "comments_limit: 60000", "comments_max_size: 1GB",
		"chat: yes please", "extras_timeout: 0s", "extras_timeout: -1m"} {
		if _, _, err := Load(writeConfig(t, bad+"\n", 0o600)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
