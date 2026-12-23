//go:build !windows

package ytdlp

func fileBusy(error) bool { return false }
