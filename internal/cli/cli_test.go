package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/buildinfo"
)

var testInfo = buildinfo.Info{Version: "1.2.3", Commit: "abc1234", Date: "2026-12-10"}

func TestExecute(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "version command", args: []string{"version"}, wantStdout: "yt2aorg 1.2.3 (commit abc1234, built 2026-12-10)\n"},
		{name: "version flag", args: []string{"--version"}, wantStdout: "yt2aorg 1.2.3 (commit abc1234, built 2026-12-10)\n"},
		{name: "no arguments prints help", args: nil, wantStdout: "Usage:"},
		{name: "unknown command fails", args: []string{"nope"}, wantCode: 1, wantStderr: `unknown command "nope"`},
		{name: "version rejects arguments", args: []string{"version", "extra"}, wantCode: 1, wantStderr: "unknown command"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Execute(context.Background(), tt.args, &stdout, &stderr, testInfo, Deps{})
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d (stderr: %q)", code, tt.wantCode, stderr.String())
			}
			if !strings.Contains(stdout.String(), tt.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout.String(), tt.wantStdout)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}
