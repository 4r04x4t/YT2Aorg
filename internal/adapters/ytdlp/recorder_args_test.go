package ytdlp

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
	"github.com/4r04x4t/YT2Aorg/internal/core/ports"
)

func TestLiveRecorderArgumentsKeepStreamCopy(t *testing.T) {
	request := ports.LiveRecordRequest{
		JobID: "job", ID: "video", Dir: t.TempDir(),
		ResumeSequence: 3, SegmentDuration: 30 * time.Minute, Chat: domain.ChatMessages,
	}
	ytArgs := liveYtDlpArgs(request)
	if !slices.Contains(ytArgs, "live_chat") || !slices.Contains(ytArgs, "--write-subs") {
		t.Errorf("yt-dlp chat args missing: %q", ytArgs)
	}
	for _, want := range []string{"--wait-for-video", "--live-from-start", "-o", "-"} {
		if !slices.Contains(ytArgs, want) {
			t.Errorf("yt-dlp args %q lack %q", ytArgs, want)
		}
	}
	wait := slices.Index(ytArgs, "--wait-for-video")
	if wait < 0 || wait+1 >= len(ytArgs) {
		t.Fatal("yt-dlp wait interval is missing")
	}
	if seconds, err := strconv.Atoi(ytArgs[wait+1]); err != nil || seconds <= 0 {
		t.Errorf("yt-dlp wait interval = %q, want positive seconds", ytArgs[wait+1])
	}
	ffArgs := liveFFmpegArgs(request)
	joined := strings.Join(ffArgs, " ")
	for _, want := range []string{"-c copy", "-f segment", "1800", "-segment_start_number 3", "video-%06d.mkv"} {
		if !strings.Contains(joined, want) {
			t.Errorf("ffmpeg args %q lack %q", ffArgs, want)
		}
	}
	if err := validateLiveRequest(ports.LiveRecordRequest{}); err == nil {
		t.Fatal("invalid live request accepted")
	}
}

func TestClosedLiveSegmentsAreOrdered(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"video-000002.mkv", "video-000001.mkv", "other.mkv"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := closedLiveSegments(dir, "video")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].sequence != 1 || files[1].sequence != 2 {
		t.Fatalf("files = %+v", files)
	}
}
