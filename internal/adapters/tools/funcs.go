package tools

import "context"

// Package-level forms of the Manager methods, with the signatures of the M1
// spec. Each builds a Manager for dataDir with opts and calls the method;
// callers that make several calls can keep a Manager from New instead.

// Detect finds a tool in <dataDir>/bin, then on the PATH, and reads its
// version. The spec's Detect(ctx, name) has no data directory, but it must
// know where <data>/bin is, so dataDir is a parameter here.
func Detect(ctx context.Context, dataDir, name string, opts ...Option) (Tool, error) {
	return New(dataDir, opts...).Detect(ctx, name)
}

// InstallYtDlp installs yt-dlp for goos/goarch into <dataDir>/bin; see
// Manager.InstallYtDlp.
func InstallYtDlp(ctx context.Context, dataDir, goos, goarch string, opts ...Option) (string, error) {
	return New(dataDir, opts...).InstallYtDlp(ctx, goos, goarch)
}

// InstallDeno installs Deno for goos/goarch into <dataDir>/bin; see
// Manager.InstallDeno.
func InstallDeno(ctx context.Context, dataDir, goos, goarch string, opts ...Option) (string, error) {
	return New(dataDir, opts...).InstallDeno(ctx, goos, goarch)
}
