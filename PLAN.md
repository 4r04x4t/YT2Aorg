# YT2Aorg — implementation plan

Status: **approved; M0 and M1 done** (M1's real upload test waits for Internet Archive keys); **next: tasks M1–M8**, see [docs/dev/next-tasks-prompt.md](docs/dev/next-tasks-prompt.md); after that M9–M16 (§12) · updated 2026-12-10 · repo: https://github.com/4r04x4t/YT2Aorg
Research: [2023-article-and-old-repos.md](docs/research/2023-article-and-old-repos.md) · [serverless-hosting.md](docs/research/serverless-hosting.md) ·
[telegram-serverless-and-spikes.md](docs/research/telegram-serverless-and-spikes.md) ·
[tubeup-analysis.md](docs/research/tubeup-analysis.md)

## 1. Product in one sentence

YT2Aorg archives videos from **any site yt-dlp supports** to the Internet Archive, uploading each
video as soon as it is downloaded. You drive it from a **Telegram bot**, a **web UI** or the **CLI**,
and run it either on **any 24/7 computer or VPS** (one Go binary, install script, jails, Docker) or
**fully serverless** (Telegram Serverless + Scaleway/Azure workers) for €0 in normal use.

## 2. Priorities (in order)

1. **Go first**: everything in Go; other languages only where a platform forces it (D2).
2. **Easy to run anywhere**: install script, jails, containers, serverless.
3. **Free / cheapest**: Oracle Always Free VM, Scaleway and Azure free tiers, Telegram Serverless.
4. **Comprehensive Telegram bot + web UI** with the same features, **multi-language** (English + Hungarian).
5. **Low storage**: at most one video on disk per worker.
6. Clean, tested, documented code from the first commit (§8).

## 3. Key decisions

| # | Decision | Why |
|---|---|---|
| D1 | **Go 1.27**, `CGO_ENABLED=0`, Linux/macOS/FreeBSD/Windows, amd64 + arm64 | One binary for every 24/7 machine |
| D2 | **Go first, JS only where unavoidable**: all logic in Go. The web front-end is HTML + JS by design (D11). Telegram Serverless layer, in order of preference decided by spike S3: (1) Go → WebAssembly inside Telegram Serverless, (2) thin JS adapter, (3) skip it and run the Go server (Track A) as the control plane on Scaleway Serverless Containers + Turso | Your Go mandate |
| D3 | **Two tracks sharing one Go core** (§6): **A — self-hosted** (`yt2aorg serve`) and **B — serverless** (Telegram Serverless control plane + cloud workers) | Developed in parallel after the MVP |
| D4 | **yt-dlp, Deno, ffmpeg** stay external; `yt2aorg setup` installs/updates them per OS/arch. **PhantomJS** (suggested by the 2023 article) is dead: yt-dlp now runs YouTube's JavaScript in **Deno**. Headless-browser successors (Playwright, Puppeteer, Selenium, Cypress, jsdom) are not needed for downloading; **Playwright** is used only for the dashboard's end-to-end tests | Spike: works; no Go library keeps up with sites |
| D5 | **Strictly sequential, upload immediately**: for a playlist, channel or bulk list, videos are processed **one after another**: download one video → upload it to archive.org right away → verify → delete it → only then start the next download. Side files upload during the download. So the disk never holds more than one video, whatever the list length (tested: the next download starts only after the previous video's folder is gone). Disk mode: download + merge to the worker disk (never RAM-backed `/tmp` on Scaleway) | Saves storage as early as possible; merged size is unknown in advance and IA-S3 refuses chunked uploads (HTTP 411) |
| D6 | **Size guard**: before download the worker compares yt-dlp's size estimate with the free disk. If the best-quality video does not fit, the job is parked as `needs_space` and routed to a worker with a bigger disk (or reported) — it is **not** silently downgraded. A per-channel quality cap exists only as an explicit opt-in | Best quality is the default (D28); small disks and 4–10 GB serverless limits must fail safely |
| D7 | **Native Go Internet Archive client** that writes items in **exactly tubeup's format** (read from tubeup's source): identifier `sanitize(<extractor>-<display_id or id>)` (e.g. `youtube-jNQXAC9IVRw`); files named `<id>.<ext>` (video, `.info.json`, `.description`, thumbnail, subtitles, `.annotations.xml`, `.live_chat.json`); metadata `mediatype` (movies, or audio for audio sites), `creator` (uploader → uploader_url → fallback), `collection`, `title`, `description` (newlines → `<br>`), `date` (YYYY-MM-DD), `year`, `subject` (`<Extractor>;video;<categories>;<tags>;` cut to 255 bytes), `originalurl`, `licenseurl`, `channel`, `scanner`. Golden tests compare our metadata with tubeup's for the same fixtures | Items look the same as the existing tubeup archive; existing items are detected and skipped (spike: works) |
| D23 | **Live chat archive**: chat captured during the stream and from replays via yt-dlp (`live_chat`), saved as `<id>.live_chat.json` in the item. From each chat message we keep what the public chat showed: author name, channel ID/URL, badges (member, moderator, verified), and **profile image** — avatars downloaded once per author per item into `<id>.chat_avatars.zip`. A Go renderer builds `<id>.live_chat.html` (offline replay viewer using those avatars) and an optional `.ass` overlay. Per-channel `chat: off \| messages \| messages+avatars`. **Boundary:** only data visible in the public chat; no crawling of chatters' profile pages and no cross-stream database of people | Chat is part of the broadcast and disappears with the VOD; avatar URLs expire, so images must be saved with it. Building profiles of private chatters would go beyond archiving |
| D24 | **Multi-proxy pool**: any number of HTTP/HTTPS/SOCKS5 proxies with optional labels (country, site). Strategies: round-robin, sticky per job, automatic failover on bot-check / HTTP 429 / timeout; health checks with cool-down; assignable per site or per channel (e.g. geo-blocked videos). Used for downloads (`yt-dlp --proxy`) and, optionally, uploads. Proxy credentials stored encrypted, shown masked | One blocked IP must not stop the queue; geo-restricted videos need a specific country |
| D25 | **Cookie sessions**: the user supplies their own cookies as a Netscape `cookies.txt` (bot upload, web upload, CLI `--cookies`), or on a self-hosted machine `--cookies-from-browser`. Several named sessions per site; each can be pinned to one proxy so the session keeps the same IP; validity check on import, expiry and bot-check alerts, rotation between sessions; stored encrypted (AES-GCM), never logged or shown. Sessions are per YT2Aorg user and never shared between users | Logged-in sessions pass YouTube's bot-check and age gates; a session that hops IPs gets invalidated |
| D26 | **Members-only content** (after cookie sessions, A3): detected from yt-dlp's `availability` (`subscriber_only`, `premium_only`, `needs_auth`). A channel can link a cookie session marked "member"; with it, members-only videos, posts' videos and **members-only live streams** are downloaded/recorded like any other (same observer, segments, chat). Destination per channel, `members_only:` **`skip`** (default) · **`keep-private`** → private storage target (local folder; S3-compatible / WebDAV later), same file layout and metadata as an IA item so it can be published later · **`publish`** → archive.org, only after the admin confirms once per channel that they own the content or have the creator's permission (recorded with date and user). Membership loss/expiry is detected and reported; items record `availability` at capture time | Members' own access is legitimate and VODs vanish; creators archiving their own members content is a real use. Public upload of someone else's paywalled content is not done silently |
| D27 | **Age-restricted content**: detected from yt-dlp's `age_limit` (≥ 18) and the "sign in to confirm your age" error. Needs a cookie session from an age-verified account; the job picks one automatically (session flag `age_verified`), otherwise it is parked as `needs_session` and the bot asks for cookies instead of failing. Per channel / global `age_restricted: archive` (default when a session exists) or `skip`. Items keep `age_limit` in `info.json` and get the subject tag `age-restricted`; uploads still follow the Internet Archive's terms of use | Age-gated videos are removed more often than others and cannot be fetched anonymously |
| D28 | **Original quality, no conversion**: always fetch the best available video and best available audio (`bv*+ba/b`, no resolution/codec preference that lowers quality). **Never transcode**: no re-encoding, no `--recode-video`, no audio conversion, no thumbnail conversion. The only processing is a lossless **mux** (ffmpeg stream copy) of the original video and audio streams into one container that can hold their codecs (WebM/MP4 when native, otherwise MKV), as tubeup does; live segments use `-c copy`. Option `streams: mux` (default) or `separate` (upload the untouched video and audio files as delivered by the site). Format IDs, codecs and bitrates are kept in `info.json` | An archive should hold what the site served, bit for bit where possible |
| D29 | **Google Colab support**: an official notebook (`deploy/colab/YT2Aorg.ipynb`, "Open in Colab" badge in the README) that downloads the release binary with checksum verification, runs `yt2aorg setup`, and then offers three cells: archive URLs once, run a temporary attached worker (`worker --poll`), or run the bot for the session. Secrets come from **Colab Secrets** (`google.colab.userdata`) or a hidden `getpass` prompt, never typed into a cell or saved in the notebook; optional Google Drive mount only for the job ledger. The notebook is tested in CI by executing it against a fake archive | The 2023 article's main free method; its `ia configure --password` cell leaked credentials. Colab sessions are temporary (hours) and Google's usage rules apply, so it is a helper, not a 24/7 host |
| D30 | **Any YouTube link, every channel section**: one resolver normalises every link form to a canonical target — channel (`/@handle`, `/channel/UC…`, `/c/name`, `/user/name`, bare `@handle`, `music.youtube.com`), video (`watch?v=`, `youtu.be/`, `/shorts/`, `/live/`, `/embed/`, with or without `list=`/timestamps), playlist, clip, and post links. A channel is stored by its permanent `UC…` ID, so renamed handles keep working. Each channel **section is a separate, selectable source**: Videos, Shorts, Live (streams), Playlists, Podcasts, Releases, Courses, and Posts (attached videos); defaults: Videos + Shorts + Live. Sections are listed with `yt-dlp --flat-playlist` per tab, de-duplicated by video ID across sections and playlists | Channels spread content over tabs that `/videos` alone misses (shorts, streams, playlist-only uploads) |
| D31 | **Never archive what archive.org already has**: before any download the worker checks (1) the local ledger, (2) the tubeup identifier `<extractor>-<id>` via the Metadata API, (3) an archive.org search for the same `originalurl` / video ID under other identifiers. A hit → job `skipped` with a link to the existing item, nothing is downloaded or uploaded. An existing item is never overwritten or modified; if it looks incomplete (no video file) the bot reports it and the user decides (`--force` uploads under a new identifier suffix). Checks are cached so channel scans stay cheap | No duplicates, no wasted bandwidth, no touching other people's items |
| D32 | **Privacy scrub before upload**: `info.json` and logs are cleaned of the downloader's IP address (the `ip=` parameter and signed temporary media URLs), proxy addresses, cookie/session values, local file paths and user names. Everything else in `info.json` stays as yt-dlp wrote it. A test fails if an uploaded fixture contains an IP or a secret | tubeup issue #192: it publishes the uploader's IP inside `info.json` |
| D33 | **"Confirm you're not a bot" handling (must-have)**: the yt-dlp adapter classifies bot-check failures ("Sign in to confirm you're not a bot", HTTP 429/403 patterns, "try again later") as `ErrBotCheck`; the job becomes `blocked`, not `failed`. **Recovery ladder**, automatic and in order: (1) back off with jitter and retry later at a lower request rate; (2) retry with one of the user's own logged-in cookie sessions (D25); (3) use yt-dlp's supported PO-token provider when one is configured; (4) switch proxy (D24) or hand the job to another worker, e.g. an attached home worker; (5) park as `needs_attention` and message the user with buttons: upload fresh cookies · retry now · retry on another worker · skip. **Prevention**: per-site rate limits and sleep intervals, one YouTube download per IP at a time, channel scans through RSS instead of page loads, scheduled yt-dlp updates, health score with cool-down per IP and session, block-rate shown in `/check`. YT2Aorg does **not** solve CAPTCHAs and does not create accounts | The most common failure on servers and cloud IPs; the queue must degrade and ask for help, not die |
| D34 | **Data and storage caps**: a **data cap** counts bytes downloaded + uploaded per period (day/month; global, per worker, per channel) — before each download the estimated size ×2 must fit the remaining budget, otherwise the job is `blocked` with `ErrDataCap` and resumes in the next period; a **storage cap** (`max_work_bytes`) limits the largest download the work directory may hold, plus a free-space reserve. Usage shown in `/stats`, `check` and the dashboard; alerts at 80 % and 100 % | Metered VPS/mobile/cloud traffic and small disks must never be overrun |
| D35 | **Live streams archived from 0:00**: a stream that is already running is recorded **from its very beginning**, not from the moment it was detected — yt-dlp `--live-from-start` (YouTube DASH; works while the stream's DVR window still covers the start, normally up to ~120 h), `ytarchive`-style fragment fetching from sequence 0 as fallback, and Twitch/Kick via their VOD-while-live playlists. If the beginning is no longer available, recording starts at the earliest available point and the item records `live_from_start: false` with the first captured timestamp. Detected-but-already-running streams are prioritized in the queue; segments upload as they complete (D21) | Viewers and archivists need the whole broadcast, including the start that happened before detection |
| D36 | **Threads and rate limits are settings**: `threads.downloads` (parallel videos, 1–16, **default 1 = strictly sequential, D5**; values above 1 are an opt-in for big disks, and each thread still finishes download → upload → delete for its own video before taking the next), `threads.uploads` (1–8, default 1), `threads.fragments` (yt-dlp concurrent fragments per video, 1–32, default 1), `threads.live` (live streams recorded at once by `serve`, 1–4, default 1, in addition to downloads); `rate_limit.download` / `rate_limit.upload` (bytes/s, default unlimited), `rate_limit.sleep_requests` (pause between metadata requests, default 1 s) and `rate_limit.sleep_min`/`sleep_max` (random pause between videos, default 5–15 s). Global in `config.yaml`, overridable per site and per channel, editable from bot and dashboard; parallel downloads are still bounded by the storage cap (D34) | Users with fast lines want speed; polite defaults keep bot checks (D33) rare |
| D37 | **RAM disk when possible**: `ramdisk: off \| auto \| <path>` (default off). `auto` uses `/dev/shm/yt2aorg` on Linux; on macOS/FreeBSD/Windows a user-created RAM disk can be given as a path. A video goes to the RAM disk only when its size is known and it fits there with the free-space reserve to spare (counting other downloads in progress); otherwise the normal work directory is used. On Scaleway Jobs `/tmp` is already RAM-backed and counts against the job's memory, so the worker sizes memory accordingly | Faster I/O and no SSD/SD-card wear on small devices (Raspberry Pi), without risking out-of-memory |
| D38 | **Multithreading** (`threads.downloads` > 1, opt-in): a worker pool processes several videos at once; each worker keeps the D5 rule for its own video (download → upload → verify → delete). Disk space, the storage cap and the data cap are **claimed** per video, so workers never overbook them — a video that fits once another finishes **waits** instead of failing. Results stay in list order; a bot check stops new starts for all workers; progress events are serialized | Faster archiving on big disks and fast lines while keeping storage guarantees |
| D8 | **Multi-site from v0.1**: YouTube, Twitch VODs, Vimeo, Niconico, Bilibili, SoundCloud (audio → `opensource_audio`) covered by fixture tests; any other yt-dlp site works best-effort | Not YouTube-only |
| D9 | **i18n from the start**: all user-facing text (bot, web UI, CLI messages) in message catalogs (`go:embed`, one file per language); **English + Hungarian** shipped; language per user (Telegram `language_code`, overridable) | Translatable from day one |
| D10 | **Go Telegram bot** (`github.com/go-telegram/bot`): long polling on a 24/7 machine, webhook with `secret_token` when exposed/serverless | Same Go bot in Track A and as Track B fallback |
| D11 | **Web dashboard in HTML + JavaScript**: one front-end (`web/`, Vite + Svelte 5, plain JS with JSDoc types, small static bundle) used **both** as the browser dashboard and as the **Telegram Mini App**. Go serves it embedded (`go:embed`) plus a JSON + SSE API; in Track B Telegram Serverless hosts the same build. Go keeps all logic behind the API | Browser UI belongs in HTML/JS; one codebase for browser and Mini App |
| D12 | **Pluggable workers** behind one `Worker` port: local (in-process), attached remote worker (`worker --poll`), **Scaleway Serverless Jobs**, **Azure Container Apps Jobs** | Scaleway: free tier, no per-GB egress, 24 h, 10 GB. Azure: free compute grant + 100 GB egress/month, 4–8 GB disk. Both verified |
| D13 | **Job store**: SQLite (`modernc.org/sqlite`) self-hosted; Telegram Serverless DB or Turso serverless | Same schema where possible |
| D14 | **Auth**: Telegram user-ID allowlist with roles; web login by one-time link from the bot; Mini App via signed `initData`; CSRF + secure cookies | One identity everywhere |
| D15 | **Secrets** from env / `0600` file / provider secret stores; cookies.txt stored encrypted (AES-GCM); never in logs, git, DB plaintext or UI | Fixes the old leaks |
| D16 | **Channel observer**: YouTube RSS feed (`/feeds/videos.xml?channel_id=…`, no API key, cheap, verified reachable) polled per channel, plus **WebSub push** (YouTube's PubSubHubbub hub) when the server has a public URL; `yt-dlp --flat-playlist` on `/videos` and `/streams` as backfill and for other sites (Twitch, Kick…). **Automatic archiving** per channel: `auto: on|off`, schedule (interval or cron, optional quiet hours), optional delay after publish (e.g. 6 h so titles/edits settle), daily limits (videos, GB) and a backfill switch for older videos | Detect new uploads and **scheduled/started live streams** within minutes, and archive them without anyone sending a link |
| D20 | **Live recording is a core feature, not experimental**: the observer schedules a recorder for every upcoming/started stream (`--wait-for-video`, record from start while YouTube's DVR window allows). Recorder backends behind a port: **yt-dlp** (default, maintained), **streamlink** (Twitch/Kick), **ytarchive** (Go, MIT, but last release 2024-09 → optional). Live chat saved too | VODs often become **members-only, edited, or deleted after the stream**; recording live is the only way to keep them |
| D21 | **Segmented live upload**: ffmpeg `-c copy` into 30–60 min segments; each closed segment uploads to the same IA item and is deleted → disk need = one segment, any stream length. When the stream ends: final metadata, and if a public VOD appears later it is added to the item | Low storage + Scaleway 10 GB disk + 24 h limit |
| D22 | **What gets uploaded**: anything that is **public when captured** is recorded and uploaded — including **public live streams**, and their recordings **stay archived even if the creator later makes the VOD members-only**, edits or deletes it. Only content that is **paywalled at capture time** (members-only videos, members-only live streams, which need membership cookies to watch) is never auto-uploaded to the public archive: handled by the per-channel `members_only` setting (D26). Availability changes are detected (`availability` field) and logged | Public broadcasts are fair to preserve; redistributing paywalled content would breach creators' paid access and gets IA items removed |
| D17 | More than one video requires a collection that the user names: an own one, `opensource_movies` for public videos that stay, or `test_collection` for a try. A dry run may plan without one | Where many videos go is the user's decision. archive.org creates own collections only for users with at least 50 items, so the first ones go to a public collection ([help page](https://help.archive.org/help/collections-a-basic-guide/)) |
| D18 | **GPL-3.0-or-later**; GitHub Actions for CI only; ghcr.io images; GoReleaser | Ports tubeup; Actions terms forbid runner use |
| D19 | Only the project-local **`@tgcloud/cli`**, never bare `npx tgcloud` | Unscoped npm `tgcloud` is unrelated third-party code |

## 4. Architecture

```
            Telegram ─┬─ long polling / webhook ─▶ Track A: yt2aorg serve (Go)
                      │                              bot · web UI · SQLite · scheduler
                      │                              └─ workers: local │ attached │ Scaleway │ Azure
                      └─ Telegram Serverless ──────▶ Track B: control plane (Go→WASM or thin JS)
                                                     DB · tasks · schedules · Mini App
                                                     └─ workers: Scaleway │ Azure │ attached
   every worker:  yt-dlp → disk → IA-S3 upload → verify → delete → report
```

Go layout (hexagonal, `depguard` enforced):

```
cmd/yt2aorg/            archive, serve, worker, check, setup, jobs, version, completion
internal/core/          domain, ports, metadata (pure), app use cases, i18n catalogs
internal/adapters/      ytdlp, iarchive, sqlstore, telegram (bot), web, workers/{local,remote,scaleway,azure}, disk, secretbox
internal/cli/  config/
bot/                    Track B Telegram Serverless project (Go→WASM glue or thin JS)
web/                    dashboard + Mini App front-end (HTML, CSS, JS; Vite + Svelte), built into internal/adapters/web/dist
deploy/                 install.sh, install.ps1, freebsd-jail/, nspawn/, systemd/, compose/, scaleway/, azure/, oracle-free-vm.md
```

Job lifecycle: `queued → leased → downloading → uploading → verifying → done`, or `failed`
(retry with backoff), `skipped` (already on IA), `cancelled`.

## 5. User-facing features (bot, web UI and Mini App share them)

- Send link(s) or a `.txt` list → preview (title, site, duration, size estimate, collection) with
  **Archive / Quality / Collection / Cancel** buttons; progress in one edited message → IA link.
- **Automatic mode**: watched channels are archived on their schedule (new videos + live streams) with no user action; the bot reports each finished item.
- `/queue` `/job` `/retry` `/cancel` `/history` `/stats` · `/channels` (add/remove/pause, auto on/off, schedule, daily limits, collection,
  quality cap, interval, livestream mode, proxy) · `/cookies` (named sessions, encrypted; alert on bot-checks and expiry) · `/proxies` (add/remove/test, strategy) · `/check` ·
  `/users` (admin) · `/settings` · `/lang` · `/web` (login link) · `/help`.
- Web UI / Mini App: dashboard (queue, live progress, workers, disk, free-tier usage), add/bulk add,
  job detail with timeline, channels, users, cookies, settings, searchable history; mobile-first.
- CLI: `archive <url>... [--dry-run]`, `serve`, `worker [--poll]`, `jobs`, `check`, `setup`.

## 6. Milestones

Shared start, then **two tracks in parallel**. Live recording comes right after v0.1 (A2). Docs + changelog in every slice.

| # | Slice | Done when |
|---|---|---|
| **M0** | **Skeleton & quality gate** (Go only): `go mod`, cobra `version`, golangci-lint (+depguard), lefthook, CI (lint, `-race`, coverage gate, Linux/macOS/Windows/FreeBSD build), GoReleaser snapshot, LICENSE, README, CHANGELOG, CONTRIBUTING, `docs/` skeleton, ADRs | CI green; first push to GitHub |
| **M1** | **Go MVP**: `setup`, `check`, `archive <url> [--dry-run]`, metadata mapping, IA client, disk mode, **best-quality mux without transcoding** (D28), size guard, `--cookies` and `--proxy` (single), **multi-site fixtures**, **i18n catalogs (en, hu)** | Real videos from YouTube + one other site archived; re-run skips them |
| **A1** | **Standalone server + Go bot**: `serve` with SQLite queue, local worker pool, Go Telegram bot (long polling) core flow (link → preview → archive → IA link, `/queue` `/job` `/cancel` `/history` `/lang`), **installer + guided setup**: `install.sh` / `install.ps1` (download, checksum, service) then an interactive `yt2aorg setup` wizard (installs yt-dlp/Deno/ffmpeg, asks for IA keys and bot token without echoing them, writes a `0600` config, runs `check`); both also work unattended with flags/env for scripts and containers | **v0.1.0 released: CLI + self-hosted Go bot, 100 % Go** |
| A2 | **Channel observer + live recorder** (moved forward): `/channels` add/remove/pause, RSS + WebSub + backfill, upcoming-stream scheduling, segmented live recording + upload, **live chat with author names, badges and profile images + HTML replay viewer** (D23), finished-VOD pickup, availability-change detection (members-only/deleted), notifications in the bot | **v0.2.0**: a watched channel's live stream is captured from start, uploaded in segments while live, and kept even if the VOD later goes members-only |
| A2b | **24/7 install paths**: FreeBSD jail (`jail.conf` + Bastille template), systemd-nspawn + hardened systemd, OpenRC/launchd/Windows service, Docker/Podman Compose, **Oracle Always Free VM guide**, **Google Colab notebook** (D29) | Installer CI-tested on Debian, Alpine, Fedora, FreeBSD, macOS, Windows |
| A3 | **Web dashboard** (HTML/JS front-end + Go API, embedded) + bot completed (channels, cookie sessions, **proxy pool**, **members-only handling + private storage target** (D26), **age-restricted handling** (D27), users, stats, settings) | All §5 features in bot and browser |
| B1 | **Serverless workers**: `worker` mode, amd64/arm64 images, **Scaleway Jobs** and **Azure Container Apps Jobs** adapters + setup scripts; `serve` can dispatch to them | A video archived by each provider, started from the A1 server |
| B2 | **Serverless control plane** (S3 decides: Go→WASM on Telegram Serverless, thin JS, or the Go server on Scaleway Containers + Turso); attached `worker --poll` | Send a link to the serverless bot → IA link; idle cost €0 |
| B3 | **Telegram Mini App**: the same `web/` build, Telegram theme + `initData` auth | All §5 web features inside Telegram |
| M2 | **Observer + live recording in serverless** (Track B): Telegram Serverless schedules run the observer; each live stream starts a Scaleway job (24 h limit) with segmented upload | 7-day run on a busy channel: no duplicates, no missed streams |

Spikes (results become ADRs): **S1** IA multipart (IA keys, before M1) · **S3** Telegram Serverless
pricing, limits, secrets, `WebAssembly` support, worker→endpoint (test bot + CLI token, before B2) ·
**S4** Scaleway/Azure job start + YouTube bot-checks on their IPs (accounts, before B1) ·
**S5** FreeBSD packages for yt-dlp, ffmpeg, Deno (before A2). Done locally: yt-dlp
metadata/download/stdout, IA exists check, IA chunked upload refused, YouTube RSS reachable. **S6** live recording: yt-dlp vs streamlink vs ytarchive reliability on real streams, from-start window, segment uploads into one IA item, detecting members-only switches, live chat capture during long streams (before A2).

## 7. Risks

- **YouTube bot-checks on cloud IPs** → cookies, PO-token support, optional proxy; self-hosted
  worker at home is the escape hatch.
- **Telegram Serverless pricing/limits unpublished** → S3; Go control plane fallback is Track A itself.
- **Deno on FreeBSD** may be missing → S5; fallback: jail runs a worker without YouTube JS support
  only if yt-dlp allows, otherwise document Linux jails/VMs.
- **Free tiers change** → workers and stores are ports; research docs re-checked each release.

## 8. Definition of Done (every change, from M0)

- **TDD**: failing test first; the commit contains both.
- gofmt/goimports, `go vet`, golangci-lint (errcheck, govet, staticcheck, revive, gosec,
  gocyclo ≤ 15, unparam, misspell, depguard), `go test -race`, **coverage ≥ 90 %** except `cmd/`
  and thin adapters (integration-tested with `httptest`/fake processes). Front-end and any JS: ESLint, Prettier, Vitest unit tests, Playwright end-to-end tests, Lighthouse/axe accessibility checks,
  `tsc --checkJs`, tests.
- **Format compatibility**: golden tests prove metadata and file names match tubeup for every fixture site; chat parser/renderer tested with recorded `live_chat.json` fixtures.
- **Front-end follows [Modern Web Guidance](https://github.com/GoogleChrome/modern-web-guidance)**
  (Chrome, Edge, Firefox and MDN teams): its skill is installed for coding agents before any `web/`
  work, guides are looked up (`npx modern-web-guidance search …`) before choosing a pattern, native
  platform features (dialog, popover, view transitions, container queries, `:user-invalid`) are
  preferred over JavaScript libraries, and CI runs `npx modern-web-guidance legacy-scan web/`.
- Every user-facing string goes through the i18n catalog; CI fails on missing `en`/`hu` keys.
- lefthook runs the fast checks before each commit; CI runs everything.
- **CHANGELOG.md in [Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/) format**: entry under
  `## [Unreleased]` (Added/Changed/Deprecated/Removed/Fixed/Security) for every user-visible change;
  releases move it to `## [x.y.z] - YYYY-MM-DD`; SemVer; GoReleaser uses it as release notes; CI fails
  without an entry (label `skip-changelog` for pure refactors/CI).
- Conventional Commits.
- **Documentation in the same change**: doc comments on exported code and the matching `docs/` page.
- No secrets in code, logs, DB plaintext, fixtures or error messages.
- Changes to §3 get an ADR.

## 9. Documentation layout

```
README.md  CHANGELOG.md  CONTRIBUTING.md
docs/
  user/         getting started, bot commands, web UI, Mini App, FAQ, troubleshooting (en + hu)
  deploy/       install script, FreeBSD jail, systemd-nspawn/systemd, Docker/Podman,
                Oracle Always Free VM, Scaleway, Azure, Telegram Serverless
  config.md  architecture.md  research/  adr/NNNN-title.md
```

## 10. Still open

Nothing blocks M0. Accounts are needed later: IA S3 keys (S1/M1), a Telegram test bot (A1),
Scaleway + Azure (S4/B1), Telegram Serverless CLI token (S3/B2). You enter all credentials yourself.

## 11. M1 — Go MVP tasks

All 15 tasks are implemented and reviewed (2026-12-10): a five-angle review confirmed 37 findings,
all fixed. Only the real upload test is open; it needs your Internet Archive keys. Beyond the list: config, caps, threads, rate limits, RAM disk, workers, installers,
Colab notebook and Hungarian messages were added on request.

| # | Task | Package |
|---|---|---|
| 1 | Domain types: `Video`, `Item`, `Metadata`, sentinel errors | `internal/core/domain` |
| 2 | Identifier: tubeup-compatible `sanitize(<extractor>-<id>)` | `internal/core/metadata` |
| 3 | Metadata mapping `info.json` → IA fields, golden tests from tubeup fixtures | `internal/core/metadata` |
| 4 | Privacy scrub of `info.json` (IP, signed URLs, paths) | `internal/core/metadata` |
| 5 | Link resolver: every YouTube link form → canonical target | `internal/core/links` |
| 6 | Message catalogs (en, hu) and lookup | `internal/core/i18n` |
| 7 | IA client: "already archived?" (identifier + `originalurl` search) | `internal/adapters/iarchive` |
| 8 | IA client: upload one file with metadata headers, retries, verify | `internal/adapters/iarchive` |
| 9 | yt-dlp adapter: resolve a URL to videos (`-J`), classify errors (bot-check, age gate, members-only, unavailable) | `internal/adapters/ytdlp` |
| 10 | yt-dlp adapter: download one video, best quality, mux only | `internal/adapters/ytdlp` |
| 11 | Use case: skip existing → download → upload → verify → delete | `internal/core/app` |
| 12 | `yt2aorg archive <url>... [--dry-run] [--cookies] [--proxy] [--collection] [--meta]` | `internal/cli` |
| 13 | `yt2aorg check` (tools, keys, disk) | `internal/cli` |
| 14 | `yt2aorg setup` (install/update yt-dlp, Deno; guided config) | `internal/cli`, `internal/adapters/tools` |
| 15 | Docs, changelog, real-video test on this machine (needs your IA keys) | `docs/` |

## 12. After M8: tasks M9–M16 (proposed)

Brief for a coding agent: [docs/dev/tasks-m9-plus-prompt.md](docs/dev/tasks-m9-plus-prompt.md).
These tasks take the project to 1.0.0. The decisions they introduce are **proposed**; mark each
"accepted" here when you agree, and the agent keeps anything not accepted behind an option that is
off by default.

| Task | Name | Ends with |
|---|---|---|
| M9 | Faster and resumable uploads (spike S1) | |
| M10 | Audit, repair and import (`yt2aorg audit`) | |
| M11 | Comments, community posts, playlist items, page captures | v0.5.0 |
| M12 | More sites as first-class citizens (Twitch, Kick, Vimeo, Niconico, Bilibili, SoundCloud, Bandcamp) | |
| M13 | Logs, metrics, health, more notifiers, backup and restore | v0.6.0 |
| M14 | Roles, per-user quotas, audit log, stable API v1 | |
| M15 | Packages, signed releases, self-update, man pages | v0.9.0 |
| M16 | Documentation site, updated guide, fuzzing, soak tests, 1.0.0 | v1.0.0 |

| # | Proposed decision | Status |
|---|---|---|
| P1 | Resume uploads file by file; streaming upload only where the size is known in advance | proposed |
| P2 | `audit --repair` only touches items the configured account owns | proposed |
| P3 | Comments and community posts are opt-in per channel and bounded in size | accepted by the owner on 2026-12-23 for comments and chat replays ([ADR-0016](docs/adr/0016-comments-and-chat-replays.md)); community posts: proposed |
| P4 | Page captures through the Wayback Machine's Save Page Now, opt-in | proposed |
| P5 | Every supported site has fixtures, a link resolver and its own rate limits | proposed |
| P6 | Metrics and health endpoints are off by default and loopback-only unless authenticated | proposed |
| P7 | Per-user quotas, an audit log, and API tokens stored hashed | proposed |
| P8 | Release artifacts are signed; installers and self-update verify signatures | proposed |
