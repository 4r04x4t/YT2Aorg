# Research: Telegram Serverless + local spike results

Date: 2026-12-10 · Input for [PLAN.md](../../PLAN.md) · See also [serverless-hosting.md](serverless-hosting.md)

## 1. Telegram Serverless (https://core.telegram.org/bots/serverless)

Read from the official page and its machine-readable copy (`/bots/serverless.md`, 1,455 lines).

**What it is:** Telegram's **own hosted runtime** for bot backends and Mini Apps. No server, no
container, no webhook to manage. Latest changes: 2026-10-06 (Mini App hosting) and 2026-12-08
(background tasks, cron schedules, cache/kv, CLI 0.3.0).

| Feature | Details |
|---|---|
| Language | **JavaScript only**, V8 isolate. Imports: the `sdk` module and project files only, **no npm packages, no filesystem** |
| Code layout | `tgcloud/handlers/<update_type>.js`, `endpoints/` (called by the Mini App), `tasks/`, `lib/`, `schema.js` |
| Database | Built-in **SQLite** with declared tables, migrations, query builder |
| Background work | `tasks.enqueue(name, input, {delay\|at})`, up to 24 h ahead; **runs at most once, no automatic retries**; can re-enqueue itself; no id, can't be cancelled |
| Schedules | cron in `tgcloud.jsonc` (UTC, no seconds field), start "within a minute" |
| Outbound HTTP | `fetch` from `sdk`; **whole response capped at 30 MB** |
| Storage | `cache` and `kv` (value ≤ 64 KB, key ≤ 128 chars, ttl ≤ 30 days) |
| Mini App hosting | build output (Vite/React/Vue/Svelte…) served at `https://app<id>.tgcloud.ai/` |
| Files | Bot API limits: upload ≤ 50 MB, `getFile` download ≤ 20 MB |
| Deploy | CLI `@tgcloud/cli` (0.3.0, 2026-12-08, MIT): `init`, `login`, `push`, `pull`, `status`, `diff`, `run` (runs local code on the platform without publishing), `migrate`, `tasks` |
| Auth | CLI access token `app<id>:<secret>` from @BotFather → bot → Serverless → CLI Access; or `TGCLOUD_TOKEN` env in CI |

**Not stated on the page:** pricing/free quota, CPU or wall-time limits per invocation, a secret
store for third-party API keys, and whether something outside Telegram (our worker) can call an
`endpoint`.

**Security note:** the CLI package is **`@tgcloud/cli`**. The *unscoped* npm package `tgcloud`
belongs to an unrelated third party (2023 canary). `npx tgcloud` is only safe **inside a project
where `@tgcloud/cli` is installed**; never run it in an empty folder.

### What it means for YT2Aorg

- It replaces the whole **control plane** for free-to-run hosting: bot handlers, the job database,
  cron for channel watching, and the **web UI as a Telegram Mini App**. Turso is no longer needed
  in this profile.
- It **cannot run the worker** (no binaries, no filesystem, 30 MB fetch cap), so videos are still
  processed by the Go worker on Scaleway Serverless Jobs, started from a task via `fetch` to the
  Scaleway Jobs API.
- It is **JavaScript-only**, which conflicts with the "Go only" rule → needs your decision (PLAN §3 D2).

## 2. Local spike results (this machine, 2026-12-10)

Tools: yt-dlp 2026.10.26, Deno 2.9.8, ffmpeg 9.1. Test video: `jNQXAC9IVRw` ("Me at the zoo", 19 s).

| Test | Result |
|---|---|
| Metadata via `yt-dlp -J` | ✅ works from a home IP with Deno installed. Gives `id`, `extractor_key`, title, uploader, `upload_date`, requested formats |
| Size known before download? | Per format **yes, exact** (`395`: 223,779 B; `251`: 252,182 B). Merged file **no**: sum 475,961 B vs real 474,396 B |
| Download + merge to file | ✅ `f.webm`, 474,396 B |
| Download + merge to **stdout** (`-o -`) | ✅ 474,381 B streamed, works |
| IA-S3 PUT with `Transfer-Encoding: chunked` | ❌ **HTTP 411 Length Required** (confirmed live) |
| IA item-exists check | ✅ `GET https://archive.org/metadata/youtube-jNQXAC9IVRw` → item exists (uploaded with the IA Python library, collection `mirrortube`); unknown id → `{}` |
| IA-S3 multipart upload | ⏳ needs your IA keys (anonymous probe only returns `InvalidAccessKeyId`) |

**Conclusions:**
1. A merged video cannot be streamed straight into IA-S3 (size unknown, chunked refused) →
   **download to the worker's disk, then upload** stays the default. Upload starts the moment the
   merge finishes; side files go up during the download.
2. tubeup-compatible identifiers (`youtube-<id>`) and the "skip if exists" check work as planned.
3. On Scaleway Jobs the download path must not be `/tmp` (RAM-backed).

## 3. Spikes that need your accounts

| Spike | Needs | Question |
|---|---|---|
| S1 IA multipart | IA S3 keys | Does IA-S3 accept multipart uploads? (would allow upload while downloading) |
| S3 Telegram Serverless | a test bot + CLI access token (you run `npx tgcloud login` yourself) | Pricing/limits, secret storage for the Scaleway key, can the worker call an endpoint, `tgcloud run` behaviour |
| S4 Scaleway Jobs | Scaleway account + API key | Start a job with per-run env from a `fetch`; does YouTube bot-check Scaleway IPs? |
