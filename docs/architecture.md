# Architecture

YT2Aorg is one Go module built as a single static binary. This page describes the code as it is
today; the [plan](../PLAN.md) lists what comes next.

## Layout

```
cmd/yt2aorg/            main: builds the context, calls wire.Deps and cli.Execute
internal/
  buildinfo/            version metadata stamped in at build time
  cli/                  cobra commands (archive, check, setup, version); thin, no business logic
  config/               paths per platform, YAML configuration loading and validation
  wire/                 composition root: builds the adapters and use cases for the CLI
  core/                 standard library only
    domain/             video info, Internet Archive item, error sentinels
    ports/              interfaces the core needs (Resolver, Downloader, Archive,
                        DiskSpace, DataBudget, JobStore, Notifier, BotCheckRecovery)
    app/                use cases: the Archiver pipeline, report, worker pool, Dispatcher
    metadata/           tubeup-compatible identifiers, file names and metadata
    comments/           comments of a video: limits, info.json list, readable page
    links/              parses pasted links into canonical targets (no network I/O)
    i18n/               message catalogs (English, Hungarian) and lookup
  adapters/
    sqlstore/           ports.JobStore: durable SQLite queue, leases and migrations
    rss/                ports.ChannelFeed: conditional YouTube Atom feed polling
    iarchive/           ports.Archive: archive.org metadata, search and IA-S3 upload
    ytdlp/              ports.Resolver, ports.Downloader and ports.ExtrasFetcher: runs yt-dlp
    telegram/           ports.TelegramClient: long polling, webhook and file transport
    tools/              finds yt-dlp, Deno and ffmpeg; installs yt-dlp and Deno (setup, check)
    disk/               ports.DiskSpace: free space per directory
    budget/             ports.DataBudget: data cap counted in a JSON file
    terminal/           cli.Prompt: reads answers and secrets from the terminal
deploy/                 install.sh, install.ps1, Colab notebook
```

## Dependency rule

```
main ──▶ cli ──────────────▶ core ◀── adapters
  │       ▲                   ▲          ▲
  └────▶ wire ────────────────┴──────────┘
```

- `internal/core` never imports adapters, the CLI, `wire`, `config` or third-party packages. The
  `depguard` linter fails the build when a non-test file under `internal/core` imports anything but
  the standard library and `internal/core/...`.
- Adapters import only `core/domain` and `core/ports` (or nothing from this module). They implement
  the ports; `terminal` implements the `cli.Prompt` interface without importing `cli`.
- `cli` depends on `config`, `buildinfo` and the core (`app`, `domain`, `i18n`), and receives
  everything else through `cli.Deps`.
- `wire` is the only package that knows every concrete adapter. `main` calls `wire.Deps` and passes
  the result to `cli.Execute`.

## Archive pipeline

`yt2aorg archive <url>...` hands each link to `app.Archiver.Archive`. It lists the videos behind the
link with yt-dlp (a link with more than one video needs a collection) and runs this pipeline for
each video:

```
check archive ─▶ check keys ─▶ read metadata ─▶ policy ─▶ claim space ─▶ download ─▶ scrub info.json
                                                                                               │
                                          delete work directory ◀─ record data ◀─ verify ◀─ upload
```

Every video ends with one status:

| Status | When |
|---|---|
| `done` | uploaded and verified |
| `planned` | `--dry-run`: the run stops after the policy check and reports the planned item |
| `skipped` | already archived, members-only (unless allowed), a live stream that has not finished, or a link that adds no video (an empty or missing channel section, or videos an earlier link already listed) |
| `blocked` | bot check, age-restricted without cookies, data cap reached, access keys or collection refused by archive.org, an item name used by a different video, or a video of unknown size that filled all the room |
| `failed` | any other error |

- Every link of a run appears in the report. A channel section that does not exist counts as empty;
  when no requested section of a channel has a video, its links are reported as `failed`.
- Already archived videos are found before anything is downloaded. Where different videos can share
  an identifier, the item's source is compared too ([ADR-0004](adr/0004-internet-archive-format.md)).
- Only one video at a time writes to an item. A worker that waited for another one, or that sees a
  finished upload since its first look, asks the archive again before it uploads.
- The archive may list a new item only hours later. Until then the process remembers which video it
  sent there, unless the archive turned the upload down before storing anything. The same link may be
  tried again, also when it redirects to another address each time. A different video that wants the
  same item is reported as `failed`, so a queued job tries it again when the archive can tell more.
- Archive.org searches inspect up to 1,000 results in identifier order. Incomplete pages, changing
  counts, duplicate identifiers or a larger unmatched result set cause an error rather than assuming
  the video is absent. Missing source URLs and ambiguous same-site ID substrings also cause an
  error unless an exact URL (including its fragment), a supported Vimeo host variant, or a
  supported YouTube video URL establishes a match. A matching search hit must still have item
  metadata. ID-only YouTube matching requires the YouTube extractor. Search indexing and updates
  are not an atomic ownership guarantee.
- The claim reserves the estimated size on disk (and against the storage and data caps) before the
  download. When the site does not tell the size, the claim is all the room there is (free space less
  the reserve, `max_work` and the data cap) and other videos wait for it. With `threads.downloads`
  above 1 such a video first gets a 2 GB share, and all the room only if the downloader reports that
  it is larger; any other failure is reported as it is. The room covers the video twice when yt-dlp
  joins streams, or may rewrite the file to repair it, as it does for HLS. The directory is measured
  every second and the download stops when it outgrows the claim, because yt-dlp's own limit does
  not cover fragmented streams. Each ordinary-video attempt uses a separate temporary
  work directory, removed when the attempt returns, whether it succeeded or not. A crash or forced
  termination can leave it behind; inspect and remove abandoned directories only after confirming no
  process is using them.
- Verification requires readable local files and checks their sizes against the remote listing. An
  error page or outage of the Metadata API does not fail a finished upload: polling goes on until the
  verify timeout (30 minutes). Only certificate errors, insecure redirects and oversized answers end
  it early.
  When the remote listing provides an MD5, it must also match; a listing without one is accepted.
  Upload and verification hashing checks for cancellation between reads; a blocked filesystem
  operation itself may not be interruptible.
- By default (`threads.downloads: 1`) videos are processed strictly one after another: each is
  downloaded, uploaded, verified and deleted before the next starts. With more downloads, that many
  workers run the same pipeline in parallel; claims keep them from overbooking the disk or the caps,
  and `threads.uploads` limits how many uploads run at the same time.
- A random pause (`rate_limit.sleep_min` to `sleep_max`) runs between two videos of the same
  worker. A bot check or rejected access keys stop new work: videos not yet started are reported as
  `blocked`. So does a refusal to create an item, unless this run has already archived a video. While
  other videos are in progress, only the second refusal counts, because the first may concern one item.

Comments and the chat replay are fetched by `app.ExtrasPipeline` when the download is finished and its
`info.json` is scrubbed, each with a yt-dlp run of its own
([ADR-0016](adr/0016-comments-and-chat-replays.md)). `Archiver.extraRoom` claims disk space and traffic
for them without waiting and never from what the video still needs. A failure becomes a warning in the
result, and a bot check also stops the run like one for a video. The `comments` core reads, cleans and
writes any number of comments as a stream.

The `sqlstore` adapter provides the durable job queue used by the server and command-line job
management: unfinished URLs are enqueued once, leases are exclusive and recover after expiry, and
progress survives a process restart. The CLI archive command still runs without the queue; the
Internet Archive client and yt-dlp retain their request-level retries.

`app.Dispatcher` leases one durable video job, runs it through the existing `Archiver`, renews the
lease and writes every pipeline transition. Failed jobs receive exponential backoff and a jittered
retry time. A bot check pauses that site, increases the yt-dlp request delay on the next attempt,
then asks `ports.BotCheckRecovery` for a healthier session or proxy. The interface has no-op
behaviour until the access-management milestone adds concrete sessions and proxies.

`app.Observer` reads the persistent channel registry, conditional `ports.ChannelFeed` results and
yt-dlp section backfills. It records public video observations before queuing, applies interval or
cron schedules, quiet hours, publication delay and daily caps, and checks Internet Archive before
creating a new job. The RSS adapter only parses bounded Atom data; all queue policy remains in the
core. A channel discovered during a scan is processed by the same `Dispatcher` and shared
`Archiver` as a manually submitted link.

Live jobs use `app.LiveArchiver` and `ports.LiveRecorder` instead of the normal one-file pipeline.
The default yt-dlp recorder pipes the original stream through ffmpeg in stream-copy mode and writes
45-minute Matroska segments. `live_segments` checkpoints each sequence and `ports.Archive.Append`
adds a file without resending item metadata; it refuses to replace a file with other content. Only
after verification and `uploaded_at` persistence is the local segment deleted. Retries first upload
uncompleted checkpoints; leftover numbered files without an uncompleted checkpoint stop the
recorder instead of being overwritten.

The live side-file stage parses only `live_chat.json` records published in the broadcast. The
`livechat` core writes escaped offline HTML and a path-safe avatar zip; the avatar adapter downloads
only referenced image hosts with same-host redirects, timeouts and byte limits.

`app.TelegramBot` holds bot commands, preview state, allowlisting and progress-message throttling
behind `ports.TelegramClient`. `internal/adapters/telegram` is only the Telegram HTTP transport:
token loading, Bot API conversion, document download, long polling and secret-verified webhooks.

## Deployment tracks

ADR [0002](adr/0002-hexagonal-two-tracks.md) plans two tracks that share the core. The self-hosted
`yt2aorg serve` is now backed by the SQLite queue and a local worker pool; the workers share one
`Archiver`, storage/data-cap claims, upload limiter and site cooldown. The serverless control plane
does not exist yet. See [deployment](deploy/README.md) for installation options.
