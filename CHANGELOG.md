# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Refreshed the continuation handoff with transfer-directory isolation and current M3 conflicts.
- Refreshed the continuation handoff with the upload budget recheck and its remaining limitations.
- Refreshed the continuation handoff with quota-state validation and cross-process accounting limits.
- Refreshed the continuation handoff with the merged queue and data-cap safeguards and their limits.
- Added `docs/dev/continue-to-completion-prompt.md` and indexed it in `docs/dev/README.md` for a
  project-wide coding-agent handoff. Next: verify current milestone status and unresolved review
  findings before continuing the roadmap.
- `yt2aorg archive <url>...` archives videos, playlists and channels from any site yt-dlp supports
  to the Internet Archive in tubeup's item format. Each video is downloaded at the best quality
  without transcoding, uploaded right away, verified and deleted before the next one starts.
  Videos already on archive.org are skipped. Options: `--batch-file`, `--collection`, `--meta`,
  `--cookies`, `--proxy`, `--streams`, `--sections`, `--fill-incomplete`, `--dry-run`,
  `--include-members-only`, `--config`. Every YouTube link form is understood: a video link with
  `list=` archives only that video, a channel link (also a bare `@handle`) expands to the chosen
  sections (default Videos, Shorts and Live). All links of one run share the pause between videos,
  the parallel workers and the stop after a bot check; a video listed twice is archived once.
- `yt2aorg check` reports whether yt-dlp, Deno, ffmpeg, the Internet Archive keys and the work
  directory are ready, with a fix for each problem.
- `yt2aorg setup` installs checksum-verified yt-dlp and Deno and stores the Internet Archive keys in
  `ia.ini` with owner-only permissions; `--non-interactive --save-keys` for scripts.
- Optional `config.yaml`: default collection, work directory, free-space reserve, storage cap,
  daily or monthly data cap, parallel downloads, fragment threads, speed limits, pauses between
  requests and videos, proxy, cookies, stream mode and RAM disk.
- The IP address of the downloader is removed from `info.json` before it is uploaded.
- Size checks sum the selected video and audio formats, reserve room for merging, and assume a
  conservative size (capped by the storage cap) when the site does not tell; failed transfers count
  against the data cap; an archive.org item without media is reported instead of skipped.
- Members-only videos are skipped unless `--include-members-only` is given; age-restricted videos
  without a cookie session, bot checks and exhausted data caps are reported as blocked with a hint.
- Google Colab notebook in `deploy/colab/`.
- Network timeouts for the Internet Archive client, including a watchdog that retries an upload
  when the server stops reading it.
- A durable, owner-only SQLite job ledger and dispatcher with atomic enqueue and lease operations,
  expired-lease recovery, heartbeats, exponential retry backoff, bot-check site pauses, cancellation,
  pagination and queue statistics.
- `yt2aorg serve` runs the persistent job queue with a shared local worker pool and handles
  shutdown by finishing or releasing its active leases. `yt2aorg jobs list|show|retry|cancel`
  inspects and controls queued work. Server lease, heartbeat, polling, backoff and attempt limits
  are configurable under `server` in `config.yaml`.
- `yt2aorg jobs add <url>...` resolves playlists and channel sections before enqueueing one job per
  video. `serve` prints a startup readiness report and refuses to run without yt-dlp or Internet
  Archive upload credentials.
- A Go Telegram bot with an allowlist, English and Hungarian messages, long polling or a verified
  webhook, link and `.txt` previews, quality and collection callbacks, editable job progress, and
  queue/history/stats/check/user commands.
- Hardened systemd, OpenRC, FreeBSD `rc.d`, launchd and Windows Service Control Manager profiles,
  installed and removed with `install.sh --service` and `install.ps1 -Service`.
- A persistent channel registry and observer core with conditional YouTube Atom feeds, section
  backfill, interval/cron and quiet-hour schedules, publication delay, daily limits, archive dedupe
  and restart-safe availability-change observations.
- `yt2aorg channels add|list|pause|resume|remove|set` and `/channels` manage watched sources, and
  `yt2aorg serve` runs the observer on the same shared archiver and SQLite registry.
- Live jobs record from the available beginning, stream-copy into 45-minute fragments, append each
  closed fragment to one Internet Archive item, delete it after a durable upload checkpoint, and
  resume failed segments without re-uploading completed ones.
- Live chat can be captured as public yt-dlp `live_chat.json` data and rendered into an escaped,
  self-contained offline HTML replay plus a bounded avatar zip; the raw chat and generated files
  are appended to the same item.
- The installers no longer fail an install when setup does not finish, and never start the
  interactive setup without a terminal.
- Messages in English and Hungarian, chosen with `--lang`, `YT2AORG_LANG` or the system locale.
- `rate_limit.upload` caps the combined upload speed and `threads.uploads` the number of parallel
  uploads.
- `yt2aorg version` command and `--version` flag that print the version, commit and build date.
- Release builds for Linux, macOS, Windows and FreeBSD on amd64 and arm64.
- Install scripts `deploy/install.sh` (Linux, macOS, FreeBSD) and `deploy/install.ps1` (Windows)
  that verify the release checksum before installing, with `--version`, `--bin-dir`, `--dry-run` and
  `--uninstall`.

### Security

- Reconstruct YouTube observer URLs from validated video IDs and reject mismatched probe identities.
- Live recording no longer passes the Telegram token, Archive.org keys or other unrelated environment
  variables to yt-dlp and ffmpeg; it now uses the same allowlist as ordinary downloads.
- Live recording rejects unsafe metadata IDs before creating files or running output templates.
- Live recording treats percent signs in the work directory as literal characters in output templates.
- YouTube feed polling validates channel and video IDs, constructs canonical video URLs, and
  refuses cross-origin redirects instead of trusting links supplied by a feed.
- A proxy password is no longer visible in the process list: it reaches yt-dlp through a private
  temporary config file that is deleted after each call.
- Signed media URLs (which identify the downloader) are removed from the uploaded `info.json`.
- Website text is stripped of terminal control characters before it is printed.
- The RAM disk directory must be private to the user.

### Fixed

- Reject ambiguous dot and empty path segments in Archive.org upload destinations.
- Refuse to infer video absence from search hits whose original URLs are missing or empty.
- `yt2aorg serve` no longer crashes when a job finishes while the Telegram bot is off, which also
  interrupted every other active download, upload and recording.
- Require an explicitly reported remote size before verifying a file, including empty files.
- Refuse to verify an expected file while its name appears more than once in the remote listing.
- Reject malformed or error-shaped Archive.org metadata responses rather than treating them as
  evidence that an item exists.
- Reject identical file names before uploads, appends or verification, preventing exact-name
  overwrites within an attempt.
- Reject verification requests with no files instead of reporting success without checking data.
- Reject stale Archive.org search hits whose metadata endpoint reports no item, rather than
  incorrectly reporting the video as already archived.
- Avoid treating arbitrary ID substrings in Archive.org search hits as the same video; ambiguous
  hits now fail closed unless an exact URL or supported YouTube video URL establishes identity.
- Paginate Archive.org search results up to 1,000 items and refuse to infer absence from malformed,
  inconsistent or larger unmatched results. Next: reconcile M3 and address the remaining
  non-atomic deduplication and ownership limitations.
- Stop upload and verification checksum work on cancellation. Next: reconcile M3 and complete the
  remaining live and ownership work.
- Fail verification when a local file is missing, unreadable, non-regular or truncated while
  hashing, instead of silently accepting the remote size alone. Next: reconcile M3 and verify
  the remaining live and ownership guarantees.
- Charge each ordinary-video upload retry against the data cap before sending it, including file
  growth beyond the initially charged size. Stop retries that exceed the remaining budget.
  Next: reconcile M3 and address the remaining non-hard-cap and ownership limitations.
- Isolate each ordinary-video transfer in its own temporary work directory, preventing concurrent
  attempts from deleting or mixing each other's files. This does not resolve remote item ownership
  races. Next: coordinate M3 integration and address the remaining handoff blockers.
- Avoid overflow in the data-cap readiness warning for very large limits. Next: verify remaining
  quota limitations and the independent roadmap blockers described in the continuation handoff.
- Recheck and atomically charge the remaining data cap before an ordinary-video upload, blocking
  uploads when the preceding download used more budget than estimated. Retry deferrals whose reset
  boundary passed during the job instead of leaving them permanently blocked.
- Serialize data-cap usage-file updates across current-version processes to avoid losing recorded
  bytes; transfer reservations are still not shared across processes.
- Require usage reconciliation when changing between daily and monthly data caps within a month,
  rather than silently restoring the whole budget.
- Reject invalid or future data-cap usage periods and missing counts rather than silently resetting
  the budget; correct the clock and reconcile the usage file when this occurs.
- Avoid deferring data-cap jobs for an extra period when usage is checked across a UTC rollover.
- Stop new ordinary-video transfers when data-cap usage cannot be measured or recorded, account for
  cancelled downloads, and charge uploads before sending; the safeguard does not survive a restart.
- Release a queued job without consuming an attempt when its site-cooldown lookup fails, and
  report lookup or release errors instead of leaving the lease to expire silently.
- Refresh the continuation handoff with the latest live-safety fixes, open PRs and known limitations.
- Block ordinary videos marked private or needing authentication instead of publishing them when
  cookies or the members-only option are present. Require explicit public availability in queued
  jobs' probe and downloaded metadata, even if the global members-only option is enabled; unlisted
  and unknown sources are blocked.
- Require live streams to be reported public and recheck access before segment and chat publication,
  retaining pending segments when checks fail. Unlisted or unknown availability is blocked;
  changes between checks or within a segment still cannot be ruled out.
- Block queued video retries from modifying matching existing items based solely on a stored
  identifier; automatic interrupted-upload recovery requires ownership verification.
- Treat percent signs and underscores literally in channel searches, consistent with job searches.
- Refuse live recorder input missing video or audio rather than silently publishing a single-stream
  segment. This also blocks genuinely single-stream broadcasts; full live media handling remains open.
- Prevent live dry runs from recording, uploading or recovering segments, and stop queued dry-run
  plans from being retried as failures.
- Check a live stream's initially reported access restrictions before recording and pass runtime
  cookie and proxy settings to its probe and recorder. Access changes after probing remain unverified.
- Coordinate per-site pauses across download workers in one server process and recheck cooldowns
  after a worker waits.
- Block live jobs from appending to an existing item without media unless filling it was requested;
  retries of the job's own checkpointed segments remain allowed.
- Omit unverified live coverage metadata instead of claiming the stream started at the beginning or
  using the recording end time as its first captured timestamp.
- Retry checkpointed live segments before starting a new recording, and refuse to overwrite
  untracked segment files. Gap-free live resume and stream selection remain unverified.
- Start exactly one dispatcher per configured download worker.
- Retry feed items after probe failures or daily quota deferrals before saving feed validators.
- Drop stale feed validators when a fresh response no longer supplies them.
- Prevent persistent data-cap usage from wrapping around and restoring spent budget.
- Reject metadata size estimates that overflow rather than treating wrapped values as small or unknown.
- Reject unrepresentable transfer estimates and prevent space reservations from wrapping around.
- Prevent overflow when accumulating channel daily byte estimates or checking the daily limit.
- Pass a valid 60-second retry interval to yt-dlp when waiting for a live stream.
- Defer channel items with unknown sizes when a daily byte estimate limit is configured.
- Overnight channel quiet hours end on the correct morning instead of suppressing scans all day.
- Persist terminal job state before sending completion notifications, avoiding false success
  messages when a job was cancelled or its lease was lost.
- Telegram progress or completion failures no longer cancel, fail or requeue a job whose archive
  outcome is already known; notification failures are best-effort and logged with the job ID.
- One invalid Telegram update no longer stops polling or webhook dispatch; handler failures are
  logged without update data and receive a localized generic reply, while invalid retry and cancel
  states receive specific replies.
- Server logging is structured and configurable as text or JSON; job state records include the job
  ID, site and identifier without message text, tokens, proxy credentials or cookie paths.
- Telegram output now caps interpolated fields, paginates long lists at Telegram's 4,096-unit
  UTF-16 message limit and preserves intended line breaks.
- Telegram previews, expanded links, resolver processes and active per-user queues are bounded and
  time-limited; expired previews and terminal progress throttles are pruned.
- Job storage no longer serializes proxy credentials or cookie paths; the server injects current
  machine-local fetch settings only for each archive run and redacts them from persisted errors.
- Telegram processing is restricted to private sender-owned chats and ignores edited messages,
  groups, supergroups and channels.
- Generic Telegram links are protected by public-host, redirect and dial-time DNS checks, are
  administrator-only by default, and can be enabled for normal users explicitly.
- Telegram templates retain intended line breaks while interpolated values replace control
  characters with safe spacing instead of joining adjacent words.
- Telegram webhooks now use constant-time secret checks, reject unsupported methods, oversized or
  malformed bodies, and route library failures through payload-free structured logging.
- yt-dlp, Deno and ffmpeg now receive an allowlisted child environment; Telegram and Internet
  Archive credentials are no longer inherited from the server process.
- Telegram diagnostics are administrator-only, collection prompts no longer swallow commands or
  live forever, roles are localized, terminal jobs reject retry, and external text cannot inject
  bidi controls, zero-width characters, mentions, URLs or commands.
- The Telegram use case now lives in the focused `internal/core/bot` package, split into command,
  callback, update, state, notification and formatting concerns, with 96.5% package coverage.
- Server assembly is injectable for lifecycle testing; 1- and 3-worker runs, bot on/off, shutdown,
  component failure and cleanup are covered, bringing wiring coverage to 90.1%.
- M1 architecture decisions now document the renewable lease state machine, SQLite schema/migration
  policy and Telegram roles/private-chat boundary in ADRs 0010–0012.
- Dispatcher contention is exercised with 1 and 3 real workers, and the full internal test suite
  passes under the race detector 20 times.
- Apply the inter-video delay before starting the next same-site job and renew its lease while waiting.
- Interrupted uploads resume only missing files; per-job persistence/lease errors no longer stop the
  server; deferrals and explicit retries use bounded attempts; bot-check cooldowns persist and grow
  across restarts; data caps resume at the next period; inter-job pauses and shutdown completion are
  preserved; runner construction retries; and queue retries, query escaping, migrations and
  retention avoid the verified SQL-store edge cases.
- Service installation keeps Deno executable on systemd, fixes OpenRC supervision and Alpine user
  creation, runs Unix setup as the service account, and keeps Windows service tools administrator-owned.
- Refresh expired in-memory site cooldowns from durable storage before allowing new requests.
- Stop observer probes after bot checks and share a persisted site cooldown with dispatchers.

<!-- Development handoff: queue audit Q1/Q3/Q5–Q12 changed archive, dispatcher, sqlstore, budget,
config and wiring tests; Q4 is M2-only. Next pending M1 review step: repeat race-count after these
fixes, cross-platform service checks, PR evidence and owner real-service instructions. -->

[Unreleased]: https://github.com/4r04x4t/YT2Aorg/commits/main
