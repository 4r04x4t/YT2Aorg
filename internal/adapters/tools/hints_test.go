package tools

import (
	"reflect"
	"testing"
)

func TestFFmpegHints(t *testing.T) {
	tests := []struct {
		goos string
		want []Hint
	}{
		{goos: "linux", want: []Hint{
			{Manager: "apt", Command: "sudo apt install ffmpeg"},
			{Manager: "dnf", Command: "sudo dnf install ffmpeg-free"},
			{Manager: "pacman", Command: "sudo pacman -S ffmpeg"},
			{Manager: "apk", Command: "sudo apk add ffmpeg"},
		}},
		{goos: "darwin", want: []Hint{{Manager: "brew", Command: "brew install ffmpeg"}}},
		{goos: "freebsd", want: []Hint{{Manager: "pkg", Command: "pkg install ffmpeg"}}},
		{goos: "windows", want: []Hint{{Manager: "winget", Command: "winget install --exact --id Gyan.FFmpeg"}}},
		{goos: "plan9", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.goos, func(t *testing.T) {
			if got := FFmpegHints(tt.goos); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("FFmpegHints(%q) = %+v, want %+v", tt.goos, got, tt.want)
			}
		})
	}
}
