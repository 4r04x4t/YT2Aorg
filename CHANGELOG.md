# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `yt2aorg archive <url>...` archives videos, playlists and channels from any site yt-dlp supports
  to the Internet Archive in tubeup's item format. Each video is downloaded at the best quality
  without transcoding, uploaded right away, verified and deleted before the next one starts.
  Videos already on archive.org are skipped. Options: `--batch-file`, `--collection`, `--meta`,
  `--cookies`, `--proxy`, `--streams`, `--dry-run`, `--include-members-only`, `--config`.
- `yt2aorg check` reports whether yt-dlp, Deno, ffmpeg, the Internet Archive keys and the work
  directory are ready, with a fix for each problem.
- `yt2aorg setup` installs checksum-verified yt-dlp and Deno and stores the Internet Archive keys in
  `ia.ini` with owner-only permissions; `--non-interactive --save-keys` for scripts.
- Optional `config.yaml`: default collection, work directory, free-space reserve, storage cap,
  daily or monthly data cap, parallel downloads, fragment threads, speed limits, pauses between
  requests and videos, proxy, cookies, stream mode and RAM disk.
- The IP address of the downloader is removed from `info.json` before it is uploaded.
- Members-only videos are skipped unless `--include-members-only` is given; age-restricted videos
  without a cookie session, bot checks and exhausted data caps are reported as blocked with a hint.
- Google Colab notebook in `deploy/colab/`.
- Messages in English and Hungarian, chosen with `--lang`, `YT2AORG_LANG` or the system locale.
- `rate_limit.upload` caps the combined upload speed and `threads.uploads` the number of parallel
  uploads.
- `yt2aorg version` command and `--version` flag that print the version, commit and build date.
- Release builds for Linux, macOS, Windows and FreeBSD on amd64 and arm64.
- Install scripts `deploy/install.sh` (Linux, macOS, FreeBSD) and `deploy/install.ps1` (Windows)
  that verify the release checksum before installing, with `--version`, `--bin-dir`, `--dry-run` and
  `--uninstall`.

[Unreleased]: https://github.com/4r04x4t/YT2Aorg/commits/main
