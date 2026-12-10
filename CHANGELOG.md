# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `yt2aorg version` command and `--version` flag that print the version, commit and build date.
- Release builds for Linux, macOS, Windows and FreeBSD on amd64 and arm64.
- Install scripts `deploy/install.sh` (Linux, macOS, FreeBSD) and `deploy/install.ps1` (Windows)
  that verify the release checksum before installing, with `--version`, `--bin-dir`, `--dry-run` and
  `--uninstall`.

[Unreleased]: https://github.com/4r04x4t/YT2Aorg/commits/main
