# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- An AES-256-GCM `SecretBox` adapter with authenticated, versioned envelopes and exclusive
  owner-only master-key file creation/loading for access credentials.
- Queued jobs select the user's eligible cookie session and site-scoped proxy at runtime. Bot-check
  failures cool down the selected session and proxy so a retry can fail over; age-restricted items
  require an age-verified session, and opting into members-only items requires member credentials.
- Age-restricted queued jobs without a suitable session park in `needs_session`, retain their place
  in the queue, and can be retried after credentials are configured.
- Telegram users can import, list and remove their own encrypted cookie sessions in private chats;
  waiting jobs can then be retried.
- Telegram link previews use the sender's eligible stored session and proxy without persisting
  their credentials. Empty access pools continue to work when no encryption key is configured.
- Observed jobs retain their channel ID and select only access records scoped to that channel
  or available to all channels; Telegram session imports accept an optional channel ID.
- Channel backfill and metadata probes use owner- and channel-scoped access. Pool selection also
  rejects missing owners and ignores records returned for another user.
- Bot-check retries prefer different eligible sessions and proxies, including after restarts;
  only access record IDs are persisted, never their credentials.
- Failed cookie sessions retain their cooldown across service restarts and become eligible again
  when it expires. Live recording materializes stored cookies privately and excludes application
  secrets from downloader and recorder subprocess environments.
- Jobs wait for an eligible cooling proxy to recover instead of exhausting retries during cooldown;
  age-restricted jobs also wait for a cooling age-verified session.
- Cookie sessions pinned to a proxy never silently switch to another proxy when their pin is
  unavailable; an explicitly supplied proxy remains an override.
- Downloader and live-recording errors redact configured proxy addresses and cookie-file paths.
- When a pinned proxy is unavailable, access selection tries other eligible sessions with their own
  proxy pins before deferring the job to the earliest recovery time.
- Proxy selection honors successful cooldown updates even when a concurrent store read is stale.
- Session cooldown recovery checks also honor concurrent successful health updates.
- Jobs do not wait for credential cooldowns that end after the session expires.
- Retried jobs wait for eligible cooling sessions instead of consuming retries anonymously after a
  session bot-check; new requests and explicitly supplied cookies keep their normal behavior.
- Downloaded metadata is checked again before upload, so a change to restricted availability
  between the initial probe and capture cannot bypass the access policy.
- Videos and streams marked private or unavailable are skipped rather than published; Telegram
  reports restricted-content skips distinctly from already-archived items.
- Live recording supplies the required yt-dlp wait interval instead of an invalid argument sequence.
- An opt-in integration test exercises the live argument list against the installed yt-dlp parser.
- Document that live access is checked before recording, not when a waiting stream starts or during capture.
- Document that resumed live recordings can duplicate footage.
- Document that live sources with separate audio and video formats may produce incomplete recordings.
- Persist discovered channel items before advancing feed validators, so transient errors and
  daily limits do not silently discard items when feeds return 304 or change.
- Share durable bot-check cooldowns between channel observers and download workers, retaining
  pending items for retry.
- Schedule YouTube backfill per section with a daily refresh, preserving successful sections across
  retries and restarts; unsupported feeds fall back to section discovery.
- Protect channel policies and ownership from stale scan writes and duplicate registrations.
- Prevent authorized Telegram channel actions from affecting a replacement channel owned by someone else.
- Require a single audio/video format for live recordings to avoid concatenating separate streams.
- Recover checkpointed live segments before restarting; refuse to overwrite untracked segment files.
- Recheck live access before segment and chat publication, without assuming restrictions stay fixed.
- The Telegram session list shows expiry and active cooldown times without exposing cookies.
- Uploaded metadata retains only common non-authentication HTTP headers, dropping credentials,
  signed referrers and malformed header structures.
- Session and proxy site scopes now use the same hostname normalization at import and runtime;
  existing access records are migrated without changing their owners or encrypted credentials.
- Source-network timeouts cool down the selected proxy and retry with another when available,
  without cooling down the cookie session. Failed proxy IDs survive worker restarts.
- CLI-managed credentials and new CLI jobs/channels use a local owner distinct from all Telegram
  users. Ambiguous pre-upgrade owner-1 credentials are quarantined and can be explicitly recovered
  for their confirmed original owner; local job and channel resolution use eligible credentials.
- Standalone archives select local credentials per source and video without sharing them across
  sites. Explicit `--cookies` and `--proxy` options retain precedence over stored access.
- Live jobs check age restrictions before recording and refuse streams already marked members-only
  or authentication-required until per-channel publication authorization is implemented.
- Queued jobs also refuse to publish members-only content until per-channel authorization exists,
  even if the global members-only option was enabled.
- Top-level archive failures now use the same restricted-content and bot-check classification as
  per-video failures, so they follow the corresponding queue recovery behavior.
- `yt2aorg setup` creates or validates the private encryption key used for proxy and cookie-session
  storage. `yt2aorg proxies add|list|remove|test` and `yt2aorg sessions add|list|remove` manage
  owner-scoped records; proxy authentication is prompted without putting passwords in process
  arguments, and imported Netscape cookies are validated and encrypted at rest.
- Administrators can inspect the configured proxy pool from Telegram with `/proxies`; proxy
  credentials are masked in the listing.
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

- A proxy password is no longer visible in the process list: it reaches yt-dlp through a private
  temporary config file that is deleted after each call.
- Signed media URLs (which identify the downloader) are removed from the uploaded `info.json`.
- Website text is stripped of terminal control characters before it is printed.
- The RAM disk directory must be private to the user.

### Fixed

- Reject short writes when creating temporary cookie files, so yt-dlp never receives partial session data.
- Restricted-content checks use the selected session's flags even when a separate machine cookie
  file is configured, preventing the file from implicitly authorizing a different stored session.
- Live jobs now pass their per-run cookie, proxy and fetch settings to both metadata probing and
  recording instead of ignoring runtime access selection.
- `serve` now creates exactly one dispatcher per configured download worker instead of starting
  duplicate dispatch loops.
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
- Interrupted uploads resume only missing files; per-job persistence/lease errors no longer stop the
  server; deferrals and explicit retries use bounded attempts; bot-check cooldowns persist and grow
  across restarts; data caps resume at the next period; inter-job pauses and shutdown completion are
  preserved; runner construction retries; and queue retries, query escaping, migrations and
  retention avoid the verified SQL-store edge cases.
- Service installation keeps Deno executable on systemd, fixes OpenRC supervision and Alpine user
  creation, runs Unix setup as the service account, and keeps Windows service tools administrator-owned.

<!-- Development handoff: queue audit Q1/Q3/Q5–Q12 changed archive, dispatcher, sqlstore, budget,
config and wiring tests; Q4 is M2-only. Next pending M1 review step: repeat race-count after these
fixes, cross-platform service checks, PR evidence and owner real-service instructions. -->

[Unreleased]: https://github.com/4r04x4t/YT2Aorg/commits/main
