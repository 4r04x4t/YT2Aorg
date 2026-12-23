package ytdlp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// TestRecordHidesParentSecretsFromChildren looks at the environment both live
// processes really received, not at the one the recorder meant to pass.
func TestRecordHidesParentSecretsFromChildren(t *testing.T) {
	const marker = "marker-secret-value"
	for _, key := range []string{
		"YT2AORG_TELEGRAM_TOKEN", "IA_ACCESS_KEY_ID", "IA_SECRET_ACCESS_KEY", "UNRELATED_SECRET",
	} {
		t.Setenv(key, marker)
	}
	dir := t.TempDir()
	ffmpegLog := filepath.Join(dir, "ffmpeg.jsonl")
	data, err := json.Marshal(fakeFFmpegConfig{Log: ffmpegLog, Segments: 1})
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "ffmpeg.json")
	if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	runner, yt := newFake(t, fakeConfig{Default: fakeResponse{Stdout: "stream"}}, Options{
		FFmpegBinary: os.Args[0],
		FFmpegEnv:    []string{fakeFFmpegEnv + "=" + cfgPath},
	})
	if _, err := runner.Record(t.Context(), liveTestRequest(t),
		func(context.Context, domain.LiveSegment) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for name, log := range map[string]string{"yt-dlp": yt.log, "ffmpeg": ffmpegLog} {
		environments := yt.readLog(log + ".env")
		if len(environments) == 0 {
			t.Fatalf("%s did not record its environment", name)
		}
		for _, environment := range environments {
			for _, entry := range environment {
				if key, value, _ := strings.Cut(entry, "="); strings.Contains(value, marker) {
					t.Errorf("%s inherited %s", name, key)
				}
			}
		}
	}
}
