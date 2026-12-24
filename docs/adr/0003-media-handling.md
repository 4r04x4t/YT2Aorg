# ADR-0003: External tools, original quality, disk mode

- Status: Accepted
- Date: 2026-12-10
- Plan decisions: D4, D5, D6, D28

## Context

No Go library keeps up with video sites; yt-dlp does, and needs Deno for YouTube and ffmpeg for
muxing. The Internet Archive's S3 API rejects uploads without a known length (HTTP 411 for chunked
transfer encoding, verified 2026-12-10), and the size of a muxed file is not known in advance.

## Decision

- yt-dlp, Deno and ffmpeg are external programs; `yt2aorg setup` installs and updates them. Only
  yt-dlp's JSON output is parsed.
- Always fetch the best video and best audio. **Never transcode.** The only processing is a
  lossless mux (stream copy); `streams: separate` uploads the untouched streams instead.
- Disk mode: download and mux one video to the worker's disk, upload immediately, verify, delete.
  Side files (thumbnail, description, `info.json`, subtitles) upload while the video downloads.
- Size guard: a video that does not fit the free disk is parked as `needs_space`, never silently
  downgraded. A quality cap is opt-in.

## Consequences

- A worker needs disk for one video (or one live segment) at a time.
- Archived files are what the site served.
- Releases must track yt-dlp closely; `setup` and scheduled updates handle that.
