package tools

// Hint is a command that installs a tool with a package manager.
type Hint struct {
	// Manager is the package manager, e.g. "apt" or "brew".
	Manager string
	// Command is the full command line to run.
	Command string
}

// FFmpegHints returns the commands that install ffmpeg on goos, most common
// package manager first. M1 does not install ffmpeg itself. It returns nil
// for an OS without a known package manager.
func FFmpegHints(goos string) []Hint {
	switch goos {
	case "linux":
		return []Hint{
			{Manager: "apt", Command: "sudo apt install ffmpeg"},
			// Fedora's own repositories ship ffmpeg-free; stream copy needs no
			// patent-encumbered encoders.
			{Manager: "dnf", Command: "sudo dnf install ffmpeg-free"},
			{Manager: "pacman", Command: "sudo pacman -S ffmpeg"},
			{Manager: "apk", Command: "sudo apk add ffmpeg"},
		}
	case "darwin":
		return []Hint{{Manager: "brew", Command: "brew install ffmpeg"}}
	case "freebsd":
		return []Hint{{Manager: "pkg", Command: "pkg install ffmpeg"}}
	case "windows":
		return []Hint{{Manager: "winget", Command: "winget install --exact --id Gyan.FFmpeg"}}
	}
	return nil
}
