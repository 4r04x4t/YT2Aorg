# Handoff prompt for MAI Code 2: tasks M1–M8

Copy everything below the line into MAI Code 2. It is self-contained.
Send [prompt-engineering-protocol.md](prompt-engineering-protocol.md) with it: that protocol says how
the agent must work (branches, commit size, security checklist, tests, evidence).

---

You are continuing work on **YT2Aorg**, a Go program that archives online videos to the Internet
Archive (archive.org). Repository: <https://github.com/4r04x4t/YT2Aorg> (branch `main`, module
`github.com/4r04x4t/YT2Aorg`, Go 1.27, license GPL-3.0-or-later).

Your job: implement the **eight tasks M1–M8** in section 6, in order. Together they are everything
that remains in `PLAN.md`. Sections 1–5 are binding rules; read them first.

| Task | Name | Plan milestone | Ends with |
|---|---|---|---|
| M1 | Self-hosted server and Telegram bot | A1 | release v0.1.0 |
| M2 | Channel observer, live recorder, live chat | A2 | release v0.2.0 |
| M3 | Proxy pool, cookie sessions, restricted content | A3 (access part) | |
| M4 | Web dashboard | A3 (dashboard part) | release v0.3.0 |
| M5 | Container image and install paths | A2b | |
| M6 | Serverless workers (Scaleway, Azure) | B1 | |
| M7 | Serverless control plane | B2 | |
| M8 | Telegram Mini App and serverless observer | B3 + plan M2 | release v0.4.0 |

The command-line MVP (`archive`, `check`, `setup`; called "M1 — Go MVP" in `PLAN.md` §11) is
**already done**. Do not rebuild it.

## 1. Read these files before writing any code

| File | Why |
|---|---|
| `PLAN.md` | Product decisions **D1–D38** (binding) and milestones. Tasks below cite them |
| `CONTRIBUTING.md` | Definition of Done. Every rule applies to every commit |
| `docs/architecture.md` | Package layout and dependency rule |
| `docs/config.md`, `docs/user/getting-started.md` | Current user-facing behaviour |
| `docs/adr/` | Decision records; add one when you add or change an architectural decision |
| `docs/research/` | tubeup format, serverless prices, Telegram Serverless findings, spikes |
| `internal/core/domain`, `internal/core/ports`, `internal/core/app` | The contracts you build on |

## 2. What exists today

Green in CI on Linux, macOS and Windows; coverage 95.9 %.

- **CLI** (`internal/cli`, cobra): `yt2aorg archive <url>...`, `check`, `setup`, `version`.
  Dependencies are injected through `cli.Deps`; `internal/wire` builds the real ones.
- **Use case** `app.Archiver` (`internal/core/app`): `ArchiveMany(ctx, urls, opts)` resolves links,
  skips what archive.org already has, then per video: claim space → download → scrub `info.json`
  → upload → verify → delete. One video at a time by default (D5); optional worker pool
  (`Workers`), upload slots (`Uploads`), RAM disk (`RAMDir`), data cap (`Budget`), storage cap
  (`MaxWorkBytes`), pause between videos (`Pause`), serialized progress events (`OnEvent`).
  Result statuses: `done`, `planned`, `skipped`, `blocked`, `failed`.
- **Ports** (`internal/core/ports`): `Resolver`, `Downloader`, `Archive`, `DiskSpace`, `DataBudget`.
- **Sentinel errors** (`internal/core/domain/errors.go`): `ErrAlreadyArchived`, `ErrBotCheck`,
  `ErrAgeRestricted`, `ErrMembersOnly`, `ErrUnavailable`, `ErrNeedsSpace`, `ErrDataCap`,
  `ErrIncompleteDownload`, `ErrIncompleteItem`, `ErrInvalidInfo`, `ErrUnsupportedURL`.
- **Core**: `metadata` (tubeup-compatible identifier and metadata, `Scrub`), `links` (every YouTube
  link form, channel sections), `i18n` (English and Hungarian catalogs).
- **Adapters**: `ytdlp` (resolve, probe, download, error classification, proxy through a private
  config file), `iarchive` (find, upload with retries, timeouts, rate limit and stall watchdog,
  verify, credentials), `tools` (install yt-dlp and Deno with checksums), `disk`, `budget`
  (data-cap file), `terminal` (prompts).
- **Config** (`internal/config`): platform paths, `config.yaml` (collection, work_dir, reserve,
  max_work, data_cap, threads, rate_limit, proxy, cookies, streams, ramdisk).
- **Deploy**: `deploy/install.sh`, `deploy/install.ps1`, `deploy/colab/YT2Aorg.ipynb`.

## 3. Rules (none are optional)

1. **Test first.** Write the failing test, then the code; one commit holds both. Table-driven
   tests. Unit tests never use the network: use `httptest`, fake processes (see the helper-process
   pattern in `internal/adapters/ytdlp/*_test.go`), in-memory fakes, fake clocks, `t.TempDir()`.
2. **`make check` passes before every commit**: `go mod tidy -diff`, `go vet`, golangci-lint v2
   with 0 issues (errcheck, gosec, revive doc rules, gocyclo ≤ 15, unparam, staticcheck, depguard),
   `go test -race`, coverage gate. Each package you add: **≥ 90 %** coverage.
3. **Hexagonal architecture.** `internal/core/**` imports only the standard library and
   `internal/core/**` (depguard enforces it). Anything from outside gets a **port** in
   `internal/core/ports` and an **adapter** in `internal/adapters/<name>`. Only `internal/wire`
   knows concrete adapters. `internal/cli` stays thin.
4. **Go first (D2).** All logic is Go. JavaScript is allowed only for the web front-end (M4, M8)
   and, if unavoidable, a thin Telegram Serverless adapter (M7).
5. `context.Context` first on anything that does I/O; no package-level mutable state; no `init()`;
   no panics outside `main`; wrap errors with `%w` and classify with the sentinel errors.
6. **Secrets**: never in code, logs, errors, fixtures, process arguments, plaintext database
   fields or any UI. Show them as `****`. Secret files are `0600`, their directories `0700`.
   Fixtures contain no real IP addresses, cookies, tokens or personal data; use documentation
   values (`203.0.113.x`, `2001:db8::`, invented names).
7. **i18n**: every user-facing string goes through `internal/core/i18n`; add keys to both
   `locales/en.json` and `locales/hu.json` (tests fail on missing keys). Hungarian must be natural
   and keep the formal register already used in the file.
8. **Docs in the same change**: doc comments on every exported identifier, the matching page
   under `docs/`, and `--help` texts. Docs state only what the code does.
9. **CHANGELOG.md** follows Keep a Changelog 1.1.0: an entry under `## [Unreleased]` (Added,
   Changed, Deprecated, Removed, Fixed, Security) for every user-visible change. For a release,
   move the entries to `## [x.y.z] - YYYY-MM-DD`, update the compare links, and push tag `vx.y.z`;
   the release workflow builds with GoReleaser and uses that section as release notes.
10. **Conventional Commits**, one concern per commit, scope = package (`feat(sqlstore): …`). Git
    hooks run through lefthook (`make hooks`); never use `--no-verify`.
11. **Cross-platform**: builds for linux, darwin, windows and freebsd on amd64 and arm64
    (`GOOS=… go build ./...`); OS-specific code behind build tags; CI tests on three systems.
12. **Dependencies**: standard library first. Already used: `spf13/cobra`, `gopkg.in/yaml.v3`,
    `golang.org/x/sys`, `golang.org/x/term`. Allowed for these tasks: `modernc.org/sqlite`
    (pure Go, no CGO), `github.com/go-telegram/bot`, a libSQL/Turso Go client (M7), and for the
    front-end Vite + Svelte 5 with Vitest and Playwright (M4). Anything else needs a
    one-paragraph justification in the commit message.
13. **Credentials and real services.** Never ask for, type, store or print the owner's keys,
    tokens or cookies. Never upload to archive.org, deploy to a cloud or call a paid API on your
    own. Build everything against fakes; real-service checks are optional tests behind
    `-tags integration` that skip without the needed environment. Where a task needs the owner's
    account, write the exact commands for the owner under "Owner steps" in the docs page.
14. **Product rules you must not break**:
    - one video at a time by default: download → upload → verify → delete, then the next (D5);
    - best quality, never transcode; only lossless mux or stream copy (D28);
    - never re-archive what archive.org has, never modify existing items (D31);
    - tubeup-identical identifiers, file names and metadata (D7); scrub `info.json` (D32);
    - a bot check blocks and backs off; it is never bypassed and CAPTCHAs are never solved (D33);
    - channels and playlists need an explicit collection (D17);
    - content that is paywalled at capture time is never published automatically (D22, D26);
    - chat archives hold only what the public chat showed: no crawling of chatters' profile
      pages, no cross-stream database of people (D23);
    - caps, threads and rate limits from `config.yaml` always apply (D34, D36–D38).

## 4. How to work

- One branch per task, `feat/m<N>-<short-name>` from the latest `main`. Several small commits per
  task, each passing `make check`. Rebase on `main`, merge when CI is green.
- Do the tasks in order; later tasks use earlier ones.
- If a rule or a decision in `PLAN.md` conflicts with a task, stop and report it. Do not invent a
  product decision. Changes to `internal/core/ports` or `internal/core/domain` must be additive
  and explained in the commit message; a changed decision gets an ADR.
- Save tokens: locate before reading (`grep -n`), read slices of files, print only failing output
  (`go test ./... 2>&1 | grep -v '^ok'`), never re-read a file you just wrote.

## 5. Report after each task

Branch and final commit; what was built (packages, public API, commands, config keys); coverage per
new package; the `make check` summary; deviations from this prompt with reasons; what you could
not verify and the owner steps needed to verify it.

## 6. The eight tasks

### M1 — Self-hosted server and Telegram bot (plan A1) → v0.1.0

**Job store** (`internal/adapters/sqlstore`, D13)
- Domain: `Job` (ID, URL, options snapshot, state, attempts, not-before, lease owner and expiry,
  identifier, item URL, error kind and message, user ID, channel ID, timestamps); states `queued`,
  `leased`, `downloading`, `uploading`, `verifying`, `done`, `failed`, `skipped`, `blocked`,
  `cancelled`.
- Port `ports.JobStore`: `Enqueue`, `Lease(ctx, owner, ttl)`, `Heartbeat`, `Update`, `Complete`,
  `Fail(retryAt)`, `Cancel`, `Get`, `List(filter, page)`, `Stats`. Expired leases become runnable.
  Enqueueing a video that already has an unfinished job returns that job.
- `modernc.org/sqlite` through `database/sql`: embedded versioned migrations, WAL, busy timeout,
  parameterized queries only.

**Dispatcher and `serve`** (`internal/core/app`, `internal/cli`)
- `Dispatcher` leases jobs and runs each through the existing `Archiver` (one video per job),
  maps results to job states, retries with exponential backoff and jitter, heartbeats leases, and
  on shutdown finishes or releases the current job.
- **Bot-check ladder (D33)**: on `ErrBotCheck` pause all work for that site, retry later at a
  lower rate, then with another cookie session or proxy (ports defined now, no-op until M3), then
  mark the job as needing attention and notify through `ports.Notifier`.
- Commands: `yt2aorg serve [--config]`, `yt2aorg jobs list|show|retry|cancel`.
- Service files in `deploy/` (hardened systemd unit, OpenRC, FreeBSD `rc.d`, launchd, Windows
  service notes) and `install.sh --service` / `install.ps1 -Service`.

**Telegram bot** (`internal/adapters/telegram`, D10, D14)
- `github.com/go-telegram/bot`; long polling by default, webhook with `secret_token` check when a
  public URL is configured. Token from the environment or a `0600` file.
- Allowlist of Telegram user IDs with roles `admin` and `user` (first admin from config). Others
  get no reply.
- A message with links (or a `.txt` document) → preview card per link (title, site, duration, size
  estimate, collection) with buttons **Archive / Quality / Collection / Cancel** → enqueue. One
  progress message per job, edited in place within Telegram's rate limits, ending with the
  archive.org link or a localized error with a hint.
- Commands: `/start`, `/help`, `/queue`, `/job`, `/retry`, `/cancel`, `/history`, `/stats`,
  `/lang`, `/check`, `/users` (admin). Language from `language_code`, changeable with `/lang`.
- The bot implements `ports.Notifier`. Bot logic sits behind a small interface over the Telegram
  client so tests drive it with fake updates.

**Tests that must exist**: concurrent leasers never get the same job; kill at every state, restart,
exactly one upload; backoff timing with a fake clock; every bot command, the allowlist, callbacks,
edit throttling, both languages; website text sanitized before sending.

**Done when** sending a link to the bot on a self-hosted server ends with the archive.org link,
the server survives `kill -9` without losing or duplicating a job, and v0.1.0 is tagged with
`docs/user/telegram-bot.md` and `docs/deploy/server.md`.

### M2 — Channel observer, live recorder, live chat (plan A2) → v0.2.0

**Observer and automatic archiving** (D16, D30, D31)
- Channel registry: canonical `UC…` ID, sections (`links.DefaultSections()` by default), required
  collection, automatic mode on/off, schedule (interval or cron, optional quiet hours), delay
  after publish, daily limits (videos, bytes), backfill switch.
- Detection: YouTube RSS feed (`/feeds/videos.xml?channel_id=UC…`, conditional requests), a
  periodic `--flat-playlist` scan per section as backfill and for other sites, optional WebSub
  push with hub challenge and signature verification.
- New videos become jobs, deduplicated against the store and archive.org. Availability changes
  (public → members-only, deleted) are detected and logged.
- Bot `/channels add|list|pause|resume|remove|set`; CLI equivalents.

**Live recorder** (D20, D21, D35)
- Port `ports.LiveRecorder`; default adapter on yt-dlp (`--wait-for-video`, `--live-from-start`),
  optional streamlink adapter for Twitch and Kick.
- A stream already running is recorded **from 0:00** while the platform still serves the start;
  otherwise from the earliest point, with `live_from_start: false` and the first captured
  timestamp in the item metadata.
- ffmpeg stream copy into 30–60 minute segments; each closed segment is uploaded to the same item
  and deleted, so disk use is one segment for any stream length. Extend `ports.Archive` additively
  for appending files. Resume after a restart without re-uploading a segment; record gaps. A
  public VOD that appears later is added to the same item.

**Live chat** (D23)
- Capture with yt-dlp (`live_chat`) as `<id>.live_chat.json`. Keep per message what the public
  chat showed: author name, channel ID/URL, badges, text, timestamp, profile image. Avatars once
  per author per item into `<id>.chat_avatars.zip` (bounded size, timeouts, only hosts the chat
  references).
- Go renderer writes `<id>.live_chat.html`: self-contained offline replay viewer, escaped content,
  no external requests. Per-channel `chat: off | messages | messages+avatars`.

**Tests that must exist**: feed parsing from invented fixtures; scheduling and daily limits with a
fake clock; dedup across restarts; a fake recorder emitting segments (ordering, crash and resume,
at most one closed segment on disk, retry of one failed segment); chat parser and renderer with
XSS cases; avatar limits; zip path safety.

**Done when** a watched channel's upload and a multi-hour test stream are archived with no user
action and bounded disk use, the item holds segments, chat JSON, avatars and the replay page, and
v0.2.0 is tagged.

### M3 — Proxy pool, cookie sessions, restricted content (plan A3, access part)

**Secret box** (`ports.SecretBox`): AES-256-GCM, key from the environment or a `0600` key file made
by `setup`, random nonce per value, tamper detection, key rotation command.

**Proxy pool** (D24): any number of `http`, `https`, `socks5`, `socks5h` proxies with labels;
round-robin, sticky per job, failover; health tracking with cool-down after bot check, HTTP 429 or
timeout; per-site and per-channel assignment; credentials encrypted and always masked.
`yt2aorg proxies add|list|remove|test`, bot `/proxies` (admin).

**Cookie sessions** (D25): the user supplies **their own** Netscape `cookies.txt` (bot document,
`yt2aorg sessions add`). Named sessions per site with flags `age_verified` and `member` (and the
channel), optional pinned proxy, per user, never shared. Validate on import; detect expiry and
bot-check failures; rotate between healthy sessions. For a job the cookies are written to a `0600`
temp file in the private work directory only for the yt-dlp call.

**Policies**: age-restricted videos without an `age_verified` session park as `needs_session` and
the bot asks for cookies (D27). Members-only content follows per-channel
`members_only: skip | keep-private | publish`; `keep-private` writes the item layout to a private
storage directory; `publish` requires a recorded admin confirmation of ownership or permission
(D26). Complete the bot-check ladder from M1 with real sessions and proxies.

**Tests that must exist**: encryption round-trip and tamper detection; the database file contains
no plaintext secret (scan its bytes); temp-file lifetime and permissions; pool fairness,
stickiness and cool-down; the policy table; no secret in any log, error or argument list.

**Done when** a job blocked on one proxy continues on another without user action, and an
age-restricted video is archived with a session and parked without one.

### M4 — Web dashboard (plan A3, dashboard part) → v0.3.0

- Go side (`internal/adapters/web`): JSON API and SSE for live progress over the same use cases
  the bot calls; the built front-end embedded with `go:embed`; listens on `127.0.0.1` by default
  and requires authentication when bound elsewhere. Login by one-time link from the bot (`/web`),
  `HttpOnly`/`Secure`/`SameSite` session cookies, CSRF tokens, strict Content-Security-Policy.
- Front-end (`web/`): HTML, CSS and JavaScript with Vite + Svelte 5 and JSDoc types. It must also
  run as the Telegram Mini App in M8, so keep one codebase and an API client that can switch
  authentication mode.
- Follow **Modern Web Guidance** (<https://github.com/GoogleChrome/modern-web-guidance>): install
  its skill for your agent if supported, look up guides before choosing a pattern, prefer native
  platform features (dialog, popover, view transitions, container queries, `:user-invalid`) over
  libraries, and run `npx modern-web-guidance legacy-scan web/` in CI.
- Pages: dashboard (queue, live progress, workers, disk, caps, recent uploads), add and bulk-add
  with preview, job detail with timeline and log tail, channels, sessions, proxies, users,
  settings, searchable history. Mobile-first, light and dark, English and Hungarian, installable.
- Quality: ESLint, Prettier, Vitest unit tests, Playwright end-to-end tests against a fake API,
  axe accessibility checks; all in CI. API handlers tested with `httptest`.

**Done when** every bot feature is available in the browser, the security checks pass (no
unauthenticated endpoint off loopback, CSRF and CSP tests), and v0.3.0 is tagged.

### M5 — Container image and install paths (plan A2b)

- Multi-stage `Dockerfile`: slim Debian runtime with ffmpeg, yt-dlp and Deno pinned and
  checksum-verified, non-root user, `/data` volume, healthcheck, `linux/amd64` and `linux/arm64`.
  GoReleaser publishes it to ghcr.io on tags; a weekly workflow rebuilds it for new yt-dlp.
- `deploy/compose/` for Docker and Podman; `deploy/freebsd-jail/` (`jail.conf` and a Bastille
  template; resolve spike S5 about yt-dlp, ffmpeg and Deno packages and record it in an ADR);
  `deploy/nspawn/`; the hardened systemd unit from M1.
- Guides: Oracle Cloud Always Free VM, and verification of the Colab notebook against a release.
- Each path has a documentation page and a CI job that installs and runs `yt2aorg check` (a
  FreeBSD VM action for the jail path).

**Done when** each install path is reproduced by CI or, where CI cannot, by documented owner steps.

### M6 — Serverless workers (plan B1)

- `yt2aorg worker`: runs exactly one job given by environment variables, reports progress and the
  result, exits with a meaningful code. Reuses `Archiver`.
- Port `ports.WorkerLauncher` with adapters `scaleway` (Serverless Jobs: start a job definition
  run with per-run environment; image must be amd64; download to the job's file system, never
  RAM-backed `/tmp`) and `azure` (Container Apps Jobs; 4–8 GiB ephemeral disk, so the size guard
  matters). API calls signed and tested against `httptest` fakes built from the providers' API
  documentation. API keys from the environment or provider secret stores.
- The dispatcher can send a job to a launcher instead of running it locally, and reconciles job
  state by polling the provider when no callback arrives.
- `deploy/scaleway/` and `deploy/azure/`: one-command setup scripts and owner steps. Resolve spike
  S4 (does YouTube bot-check these addresses) with the owner's help and record it in an ADR.

**Done when** the fake-provider tests pass for start, status, failure and timeout, and the owner
steps archive one video on each provider.

### M7 — Serverless control plane (plan B2)

- First run **spike S3** with the owner (Telegram Serverless pricing and limits, secret storage,
  whether `WebAssembly` is available, whether an outside worker can call an endpoint). Record the
  result in an ADR, then choose in this order: (1) Go compiled to WebAssembly inside Telegram
  Serverless with minimal JavaScript glue; (2) a thin JavaScript adapter that only routes updates,
  calls the database and launches jobs; (3) the Go server from M1 on Scaleway Serverless
  Containers with a libSQL/Turso job store (add a `sqlstore` driver, same schema) and the bot in
  webhook mode.
- Use only the project-local `@tgcloud/cli`; the unscoped npm package `tgcloud` is unrelated (D19).
- Attached worker: `yt2aorg worker --poll` pulls jobs from the control plane over an authenticated
  HTTPS job API (lease, progress, complete), so a home machine without a public address can work.
- Any JavaScript gets ESLint, `tsc --checkJs` and unit tests, and contains no business logic.

**Done when** a link sent to the serverless bot is archived by a cloud worker or an attached
worker, and the control plane costs nothing while idle.

### M8 — Telegram Mini App and serverless observer (plan B3 and plan M2) → v0.4.0

- The `web/` build from M4 runs as a Telegram Mini App: Telegram theme parameters, authentication
  by verifying Telegram's signed `initData` on the server (HMAC with the bot token, freshness
  check), same features as the dashboard.
- Observer and live recording in the serverless profile: scheduled checks run in the control
  plane; each live stream starts one cloud job with segmented upload inside the provider's time
  and disk limits; long streams are continued by a follow-up job without a gap or a duplicate
  segment.
- End-to-end tests against fakes for `initData` verification (valid, tampered, expired), schedule
  handling and job hand-over.

**Done when** the Mini App offers every dashboard feature inside Telegram, a seven-day fake-clock
run of a busy channel shows no duplicate and no missed video or stream, and v0.4.0 is tagged.

## 7. Open items

- The first real upload to archive.org has not been run; it needs the owner's keys, which only
  the owner enters with `yt2aorg setup`.
- Spikes in `PLAN.md` §6: S1 (IA multipart upload), S3 (M7), S4 (M6), S5 (M5), S6 (live recorder
  comparison, part of M2). Record each result in an ADR.
