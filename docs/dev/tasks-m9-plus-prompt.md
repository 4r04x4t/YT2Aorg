# Handoff prompt: tasks M9–M16 (after the plan's eight milestones)

Copy everything below the line into the coding agent. It is self-contained.
Send [prompt-engineering-protocol.md](prompt-engineering-protocol.md) with it: that protocol says how
the agent must work (branches, commit size, security checklist, tests, evidence).

---

You are continuing work on **YT2Aorg**, a Go program that archives online videos to the Internet
Archive (archive.org). Repository: <https://github.com/4r04x4t/YT2Aorg> (branch `main`, module
`github.com/4r04x4t/YT2Aorg`, Go 1.27, license GPL-3.0-or-later).

Your job: implement the **eight tasks M9–M16** in section 7. They come after tasks M1–M8
(`docs/dev/next-tasks-prompt.md`), which build the server, Telegram bot, channel observer, live
recorder, access layer, dashboard, install paths and serverless mode. M9–M16 take the project from
"feature complete" to a dependable **1.0.0**. Sections 1–6 are binding; read them first.

| Task | Name | Needs | Ends with |
|---|---|---|---|
| M9 | Faster and resumable uploads | today's code | |
| M10 | Audit, repair and import | today's code | |
| M11 | More content per item: comments, posts, page captures | M2 for live parts, otherwise today's code | release v0.5.0 |
| M12 | More sites as first-class citizens | M2 | |
| M13 | Observability, operations and notifiers | M1 | release v0.6.0 |
| M14 | Multi-user, quotas and a stable API | M1, M3, M4 | |
| M15 | Packaging, signing and self-update | today's code | release v0.9.0 |
| M16 | Documentation site, hardening and 1.0.0 | everything above | release v1.0.0 |

## 1. First: find out where the project stands

Do this before any task and include the result in your first report.

1. Read `PLAN.md` (status line, decisions D1–D38 and anything newer, §12 if present),
   `CHANGELOG.md`, `docs/architecture.md` and `docs/adr/`.
2. Check which of M1–M8 are merged: look for `internal/adapters/sqlstore`, the `serve` and `jobs`
   commands, `internal/adapters/telegram`, the observer and live recorder, `proxypool`,
   `secretbox`, `internal/adapters/web` and `web/`, `Dockerfile`, the `worker` command and the
   provider adapters.
3. A task whose "Needs" column is not merged yet is **blocked**: report it and move to the next
   task that is not blocked. M9, M10 and M15 can start from today's code.

## 2. Read these files before writing code

| File | Why |
|---|---|
| `PLAN.md` | Product decisions (binding) and milestones |
| `CONTRIBUTING.md` | Definition of Done; applies to every commit |
| `docs/architecture.md`, `docs/adr/` | Layout, dependency rule, recorded decisions |
| `docs/config.md`, `docs/user/`, `docs/deploy/` | Current user-facing behaviour |
| `docs/research/` | tubeup format, hosting prices, Telegram Serverless, spikes |
| `internal/core/domain`, `internal/core/ports`, `internal/core/app` | The contracts you build on |

## 3. What exists today (2026-12-10)

- **CLI** (`internal/cli`): `yt2aorg archive <url>...`, `check`, `setup`, `version`; dependencies
  injected through `cli.Deps`, built in `internal/wire`.
- **Use case** `app.Archiver`: `ArchiveMany` resolves links, skips what archive.org has, then per
  video claims space, downloads, scrubs `info.json`, uploads, verifies and deletes. One video at a
  time by default; optional workers, upload slots, RAM disk, data cap, storage cap, pauses.
- **Ports**: `Resolver`, `Downloader`, `Archive`, `DiskSpace`, `DataBudget`. **Sentinel errors**
  in `internal/core/domain/errors.go`.
- **Core**: `metadata` (tubeup-compatible, `Scrub`), `links` (YouTube link forms and sections),
  `i18n` (English and Hungarian).
- **Adapters**: `ytdlp`, `iarchive` (find, upload with retries, timeouts, rate limit and stall
  watchdog, verify), `tools`, `disk`, `budget`, `terminal`.
- **Config**: `config.yaml` with caps, threads, rate limits, proxy, cookies, streams, RAM disk.
- **Deploy**: `deploy/install.sh`, `deploy/install.ps1`, `deploy/colab/YT2Aorg.ipynb`.
- CI on Linux, macOS and Windows; coverage 95.9 %.

## 4. Rules (none are optional)

1. **Test first.** Failing test, then code, in one commit. Table-driven. Unit tests never use the
   network: `httptest`, fake processes (pattern in `internal/adapters/ytdlp/*_test.go`), in-memory
   fakes, fake clocks, `t.TempDir()`.
2. **`make check` passes before every commit** (`go mod tidy -diff`, `go vet`, golangci-lint v2
   with 0 issues, `go test -race`, coverage gate). Each new package: **≥ 90 %** coverage.
3. **Hexagonal architecture.** `internal/core/**` imports only the standard library and itself
   (depguard). Outside things get a port in `internal/core/ports` and an adapter in
   `internal/adapters/<name>`. Only `internal/wire` knows concrete adapters. `internal/cli` is thin.
4. **Go first (D2).** JavaScript only in the web front-end.
5. `context.Context` first on I/O; no package-level mutable state; no `init()`; no panics outside
   `main`; wrap errors with `%w`; classify with the sentinel errors.
6. **Secrets** never in code, logs, errors, fixtures, process arguments, plaintext database fields
   or any UI; shown as `****`; secret files `0600`, their directories `0700`. Fixtures hold no real
   IP addresses, cookies, tokens, names or other personal data.
7. **i18n**: every user-facing string through `internal/core/i18n`, in both `en.json` and
   `hu.json`; natural Hungarian in the formal register already used.
8. **Docs in the same change**: doc comments, the matching `docs/` page, `--help` texts. Docs
   state only what the code does.
9. **CHANGELOG.md** in Keep a Changelog 1.1.0 format: an entry under `## [Unreleased]` for every
   user-visible change. Releases move entries to `## [x.y.z] - YYYY-MM-DD`, update compare links
   and push tag `vx.y.z`.
10. **Conventional Commits**, one concern per commit, scope = package. Hooks via lefthook; never
    `--no-verify`.
11. **Cross-platform**: linux, darwin, windows, freebsd on amd64 and arm64; build tags for
    OS-specific code.
12. **Dependencies**: standard library first; every new dependency needs a one-paragraph
    justification in the commit message (license compatible with GPL-3.0-or-later, maintained,
    no CGO).
13. **Credentials and real services.** Never ask for, type, store or print the owner's keys,
    tokens or cookies. Never upload to archive.org, publish packages, push tags to registries or
    deploy to a cloud on your own. Build against fakes; real checks are optional tests behind
    `-tags integration`. Write the exact commands the owner must run under "Owner steps".
14. **Product rules you must not break**: one video at a time by default (D5); best quality, never
    transcode (D28); never re-archive or modify other people's items (D31); tubeup-identical item
    format by default (D7); scrub `info.json` (D32); bot checks block and back off, are never
    bypassed, CAPTCHAs are never solved (D33); channels and playlists need an explicit collection
    (D17); paywalled content is never published automatically (D22, D26); archives of chat or
    comments hold only what the public page showed, with no crawling of people's profiles and no
    cross-item database of people (D23); caps, threads and rate limits always apply (D34–D38).

## 5. Decisions these tasks introduce

The tasks add product decisions that are **proposed, not yet confirmed**. Check `PLAN.md` §12: if
a decision is not marked accepted there, implement behind an option that is off by default, write
the ADR as "Proposed", and list it in your report for the owner.

| # | Proposed decision | Task |
|---|---|---|
| P1 | Resume uploads file by file; streaming upload only where the size is known in advance | M9 |
| P2 | `audit` may repair only items the configured account owns | M10 |
| P3 | Comments and community posts are opt-in per channel, bounded in size | M11 |
| P4 | Page captures use the Wayback Machine's Save Page Now with the owner's keys, opt-in | M11 |
| P5 | Every supported site has fixtures, a link resolver and its own rate limits | M12 |
| P6 | Metrics and health endpoints are off by default and loopback-only unless authenticated | M13 |
| P7 | Per-user quotas and an audit log; API tokens are stored hashed | M14 |
| P8 | Release artifacts are signed; installers and self-update verify signatures | M15 |

## 6. How to work and report

- One branch per task, `feat/m<N>-<short-name>` from the latest `main`; small commits that each
  pass `make check`; rebase, merge when CI is green.
- If a rule or a decision conflicts with a task, stop and report. Changes to `ports` or `domain`
  are additive and explained; changed decisions get an ADR.
- Save tokens: locate before reading, read slices, print only failing output, never re-read a
  file you just wrote.
- After each task report: branch and commit; what was built (packages, API, commands, config
  keys); coverage per new package; the `make check` summary; deviations with reasons; proposed
  decisions awaiting the owner; what you could not verify and the owner steps to verify it.

## 7. The eight tasks

### M9 — Faster and resumable uploads

- **Spike S1 with the owner**: does IA-S3 accept S3 multipart uploads, and with which limits?
  Chunked transfer encoding is refused (HTTP 411, verified). Record the answer in an ADR.
- **Resume per file**: before uploading a file, ask the Metadata API whether the item already
  lists it with the same size and MD5; skip those. An interrupted item of the configured account
  is then completed automatically, which makes `--fill-incomplete` the default for own items
  (keep the flag for items whose owner is unknown).
- **Upload while downloading**, only if S1 allows it or the size is exact: in `streams: separate`
  mode each stream has an exact size, so it can be piped from yt-dlp to IA-S3 without touching the
  disk; in mux mode keep the disk pipeline. Never weaken the size guard or the caps.
- **Parallel side files**: upload thumbnail, description, subtitles and `info.json` concurrently
  within `threads.uploads`, the video last or first according to what IA recommends (ADR).
- Checksums computed once while reading; no second pass over large files.
- Tests: fake IA covering resume after each file, MD5 mismatch (re-upload), multipart happy path
  and abort, pipe cancellation, cap accounting for streamed bytes.

**Done when** killing the process at any point of an upload and re-running finishes the item
without re-sending completed files, and the spike result is recorded.

### M10 — Audit, repair and import

- `yt2aorg audit [--collection X | --uploader me | <identifier>...]`: lists items through the
  search and Metadata APIs and checks each against the tubeup layout: media file present, sizes
  and MD5 where local data exists, required metadata fields (title, creator, date, originalurl,
  collection, mediatype), scrubbed `info.json` (no IP address or signed URL).
  Output as a table, JSON or CSV; exit code 3 when problems are found.
- `yt2aorg audit --repair`: only for items the configured account owns (P2): re-download and
  upload missing files, fix metadata fields that YT2Aorg itself writes, replace an unscrubbed
  `info.json`. Always shows a plan first; `--yes` to apply. Never deletes anything.
- **Import**: read tubeup's `.ytdlarchive` and yt-dlp download-archive files into the local
  ledger or job store so known videos are skipped without a network check.
- **Metadata safeties** (tubeup issue #279): refuse to upload when required fields are missing;
  park the job with a clear reason. **Per-site title rules** (tubeup issue #364): opt-in, default
  stays tubeup-compatible.
- Tests: fake IA with healthy, incomplete, foreign and unscrubbed items; repair plan and apply;
  ownership refusal; import of both archive formats.

**Done when** `audit` finds every seeded problem in the fake archive and `--repair` fixes only the
ones it is allowed to.

### M11 — More content per item → v0.5.0

- **Comments** (P3): `comments: off | top | all` per channel, using yt-dlp's comment extraction,
  written into `info.json` as yt-dlp does plus a readable `<id>.comments.html` (self-contained,
  escaped, no external requests). Bounded by count and bytes. Same privacy boundary as chat: only
  what the public page shows.
- **Community posts**: text, images and polls of a channel's Posts section as their own items
  (identifier scheme recorded in an ADR), opt-in per channel, collection required.
- **Playlist items**: a small item per archived playlist with its metadata and the ordered list of
  video identifiers, so the grouping survives.
- **Chapters and all thumbnails** kept as yt-dlp provides them; nothing is re-encoded.
- **Page captures** (P4): after a successful upload, ask the Wayback Machine's Save Page Now to
  capture the watch page and the channel page, through a port with an `httptest`-tested adapter;
  opt-in, rate-limited, failures never fail the job; the capture URL is stored in the job result.
- Tests: comment bounds and HTML escaping (XSS cases), post parsing from invented fixtures,
  playlist item contents, capture request, retry and rate limit.

**Done when** an archived video can carry its comments and a page capture link, a channel's posts
and playlists can be archived, all behind options that are off by default, and v0.5.0 is tagged.

### M12 — More sites as first-class citizens

For each of **Twitch** (VODs, highlights, clips; VODs expire), **Kick**, **Vimeo**, **Niconico**,
**Bilibili**, **SoundCloud** and **Bandcamp** (audio → `mediatype: audio`, audio collection):

- a link resolver like `internal/core/links` (canonical forms, channel/user pages, sections),
  behind one `links.Parse` entry point;
- fixtures and golden metadata tests proving tubeup-compatible identifiers and metadata;
- error classification samples for that site's blocks, logins and removals;
- per-site rate limits and thread limits in `config.yaml` (`sites.<name>.rate_limit`, P5);
- observer support (listing new uploads) and, where the site has live streams, a live recorder
  adapter (streamlink for Twitch and Kick), reusing the segmented upload from M2;
- a page in `docs/user/sites.md` stating exactly what works per site.

Tests: one table per site for links, metadata and errors; a fake recorder run for one live site.

**Done when** every listed site passes its tables and the site page matches the tests.

### M13 — Observability, operations and notifiers → v0.6.0

- **Logs**: `log/slog` everywhere, text or JSON (`log.format`), levels, one line per job state
  change with job ID, redaction tested by scanning log output for seeded secrets.
- **Metrics and health** (P6): Prometheus text format at `/metrics` (queue depth, job outcomes,
  bytes transferred, cap usage, bot-check rate per site, upload retries), `/healthz` and
  `/readyz`. Off by default; loopback-only unless the dashboard's authentication is used.
- **Notifiers** behind `ports.Notifier`: generic webhook (signed with HMAC), Discord webhook,
  email (SMTP with STARTTLS), ntfy. Per-event selection (done, failed, blocked, needs attention,
  cap at 80 % and 100 %). Secrets through the secret box.
- **Operations**: `yt2aorg backup` and `restore` for the store and configuration (encrypted
  archive, never includes plaintext secrets), `yt2aorg doctor` that writes a redacted support
  bundle, documented upgrade and rollback steps, schema migrations with a dry-run mode.
- Tests: metric values after scripted job runs, notifier payloads and signatures against
  `httptest`, backup/restore round trip, doctor bundle contains no seeded secret.

**Done when** a failing job is visible in logs, metrics and a notification without any secret in
them, a backup restores on a clean machine, and v0.6.0 is tagged.

### M14 — Multi-user, quotas and a stable API

- **Roles**: `admin`, `user`, `viewer`; per-user collections, sessions and proxies stay private
  to that user; admins manage users from the bot and the dashboard; invitation links that expire.
- **Quotas** (P7): per-user daily video count and data cap on top of the global caps; clear
  messages when a quota blocks a job.
- **Audit log**: who enqueued, cancelled, changed settings, added sessions or proxies; append-only
  table, viewable by admins, exportable.
- **API v1**: the dashboard's JSON API becomes a documented, versioned API (`/api/v1`) with an
  OpenAPI description checked against the handlers in CI, API tokens (shown once, stored hashed,
  scoped, revocable), rate limiting and consistent error objects.
- Tests: an authorization matrix for every endpoint and bot command per role; quota accounting
  with a fake clock; token lifecycle; the OpenAPI file matches the routes.

**Done when** no endpoint or command is reachable by a role that should not have it, and a script
can enqueue and follow a job with an API token.

### M15 — Packaging, signing and self-update → v0.9.0

- **Packages** from GoReleaser: `.deb`, `.rpm`, `.apk` (with the systemd unit and a dedicated
  user), an AUR `PKGBUILD`, a Homebrew tap formula, Scoop and winget manifests, a FreeBSD port
  skeleton. Each has a CI job that installs it in a container or VM and runs `yt2aorg check`.
- **Man pages and shell completions** generated from the cobra commands and shipped in every
  package (tubeup issue #216 asks for a man page).
- **Supply chain** (P8): signed checksums (cosign keyless or minisign; ADR), SBOM, build
  provenance, reproducible builds verified in CI by building twice and comparing.
  `install.sh` and `install.ps1` verify the signature in addition to the checksum.
- **Self-update**: `yt2aorg self-update [--check]` downloads the release for the platform,
  verifies signature and checksum, replaces the binary atomically, keeps the previous one for
  rollback; refuses when installed by a package manager.
- Publishing to registries and taps needs the owner's accounts: write the owner steps; do not
  publish yourself.
- Tests: signature verification (valid, tampered, wrong key), atomic replace and rollback with a
  fake release server, package install jobs.

**Done when** every package installs and runs in CI, a tampered artifact is rejected by both
installers and by self-update, and v0.9.0 is tagged.

### M16 — Documentation site, hardening and 1.0.0

- **Documentation site** built from `docs/` (static generator chosen in an ADR, no tracking
  scripts), published by a workflow, in English and Hungarian. It includes the **updated guide
  that replaces the 2023 article** "YouTube videos backup to Archive.org": why archive, what you
  need, install, first archive, channels, live streams, bot and dashboard, serverless and
  self-hosted options, costs, and Internet Archive etiquette.
- **Security**: `SECURITY.md` with a reporting address chosen by the owner, a written threat model
  (secrets, cookies, proxies, the bot, the dashboard, installers, yt-dlp as untrusted input), and
  fixes for anything it reveals.
- **Fuzzing**: Go fuzz tests for `links.Parse`, `metadata.Scrub`, the ini writer, the chat and
  comment parsers and the config loader; run for a fixed time in CI.
- **Load and soak**: a fake-services test with a 10,000-job queue and a seven-day fake-clock run:
  no goroutine or file-descriptor leak, no duplicate upload, bounded memory.
- **Accessibility and translation**: an axe run on every dashboard page with zero serious issues;
  a documented process for adding a language.
- **1.0.0 checklist** in `docs/dev/release-1.0.md`: every decision has an ADR, every command and
  config key is documented, upgrade notes from each 0.x release, API v1 frozen, deprecation
  policy written; then tag v1.0.0.

**Done when** the checklist is complete, CI runs fuzzing and the soak test, the site is published,
and v1.0.0 is tagged.

## 8. Open items you should know about

- The first real upload to archive.org needs the owner's keys, which only the owner enters with
  `yt2aorg setup`.
- Spikes in `PLAN.md` §6: S1 is part of M9; S3–S6 belong to M1–M8.
