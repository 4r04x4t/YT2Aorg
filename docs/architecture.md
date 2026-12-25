# Architecture

YT2Aorg is one Go module built as a single static binary. This page describes the code as it is
today; the [plan](../PLAN.md) lists what comes next.

## Layout

```
cmd/yt2aorg/            main: builds the context, calls wire.Deps and cli.Execute
internal/
  buildinfo/            version metadata stamped in at build time
  childenv/             the allowlisted environment of yt-dlp, Deno and ffmpeg
  cli/                  cobra commands (archive, serve, jobs, channels, sessions, private, web, check, setup,
                        version); thin, no business logic
  config/               paths per platform, YAML configuration loading and validation
  wire/                 composition root: builds the adapters and use cases for the CLI
  core/                 standard library only
    domain/             video info, Internet Archive item, error sentinels
    ports/              interfaces the core needs (Resolver, Downloader, Archive,
                        DiskSpace, DataBudget, JobStore, Notifier, BotCheckRecovery)
    app/                use cases: the Archiver pipeline, report, worker pool, Dispatcher, Observer,
                        LiveArchiver
    access/             who may see a video and what happens with it; login sessions, choices, confirmations
    bot/                the Telegram bot's commands, previews and messages
    metadata/           tubeup-compatible identifiers, file names and metadata
    comments/           comments of a video: limits, info.json list, readable page
    links/              parses pasted links into canonical targets (no network I/O)
    livechat/           turns captured chat into an offline replay page
    twitch/             how Twitch names its videos, their deletion dates, reading its playlists
    i18n/               message catalogs (English, Hungarian) and lookup
  adapters/
    sqlstore/           ports.JobStore: durable SQLite queue, leases and migrations
    queuebackup/        copies of the queue in a directory that cannot hold a database, such as a cloud drive
    rss/                ports.ChannelFeed: conditional YouTube Atom feed polling
    avatar/             ports.ChatAvatarFetcher: bounded download of chat profile images
    twitchchat/         the chat of Twitch's past broadcasts, which yt-dlp cannot fetch
    secretbox/          encrypts stored logins
    sessionfile/        lends yt-dlp a private copy of a stored login and takes renewed cookies back
    privatestore/       the private folder: complete items that are kept and not published
    urlcheck/           refuses links to other sites that lead to a private network address
    iarchive/           ports.Archive: archive.org metadata, search and IA-S3 upload
    ytdlp/              ports.Resolver, ports.Downloader, ports.ExtrasFetcher, ports.DetailsFetcher and
                        ports.LiveRecorder: runs yt-dlp, and ffmpeg for live streams
    telegram/           ports.TelegramClient: long polling, webhook and file transport
    tools/              finds yt-dlp, Deno and ffmpeg; installs yt-dlp and Deno (setup, check)
    disk/               ports.DiskSpace: free space per directory
    workdir/            ports.WorkDirs: one locked directory per video; removes those of killed runs
    filelock/           file locks on every system
    itemclaim/          ports.ItemClaims: the server and commands take turns with an item
    budget/             ports.DataBudget: data cap counted in a JSON file
    terminal/           cli.Prompt: reads answers and secrets from the terminal
    web/                HTTP: JSON API, event stream and the embedded page (dist/, built from web/)
    webstate/           ports.WebAccessStore: login links and sessions as files, lock of the server
deploy/                 get.sh (one command), install.sh, install.ps1, service files, Colab notebooks
                        and their generator (colab/notebook)
test/journeys/          the finished program against copies of the sites it uses (tag journeys)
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

## Queue without a server

`yt2aorg jobs run` is `app.QueueRun`: one dispatcher that takes video jobs one after another and ends by
itself. `app.QueueFiller` first puts the next videos of a list into the queue; `app.Archiver.Pick` finds
them and leaves out what archive.org has. With `--backup`, `wire` wraps the job store so that
`adapters/queuebackup` gets a copy before each file of an upload and after each attempt. One session at a
time owns that copy; a session that has lost it stops before its next file. `app.TakeOver` brings the
uploads that were cut off into a queue that has jobs already, and `sqlstore.Store.Adopt` brings everything
into one that has none. `sqlstore/snapshot.go` lists what a copy may hold: never logins, proxies, choices or
confirmations. `app.LinkGate` keeps links closed while their
site is left alone after a bot check, and `app.QueuePlanner` makes the plan of a dry run. The Google Colab
notebook works this way ([ADR-0020](adr/0020-google-colab.md)).

## Archive pipeline

`yt2aorg archive <url>...` hands each link to `app.Archiver.Archive`. It lists the videos behind the
link with yt-dlp (more than one video needs a collection, except for a dry run) and runs this pipeline
for each video. A link that names its video, as every YouTube video link does, needs no listing:

```
check archive ─▶ check keys ─▶ read metadata ─▶ policy ─▶ claim space ─▶ download ─▶ scrub info.json
                                                                                               │
                                          delete work directory ◀─ record data ◀─ verify ◀─ upload
```

A video whose name would publish a signature, token or address of its link is refused before the
archive is asked, and again once its metadata is known
([ADR-0004](adr/0004-internet-archive-format.md)).

Every video ends with one status:

| Status | When |
|---|---|
| `done` | uploaded and verified |
| `planned` | `--dry-run`: the run stops after the policy check and reports the planned item. Of more than three videos only the first one is looked at, unless `--plan-details` is given |
| `skipped` | already archived, members-only, premium or private (unless an administrator chose otherwise; kept ones have the kind `kept_private`), a live stream that has not finished, or a link that adds no video (an empty or missing channel section, or videos an earlier link already listed) |
| `blocked` | bot check, a missing login (its job has the state `needs_session` and starts again when a fitting one is added), data cap reached, access keys or collection refused by archive.org, an item name used by a different video or perhaps by this one, an item that holds only a part of the video, a direct link whose name would publish a secret, or a video of unknown size that filled all the room |
| `failed` | any other error |

- Every link of a run appears in the report. A channel section that does not exist counts as empty;
  when no requested section of a channel has a video, its links are reported as `failed`.
- Already archived videos are found before their site is contacted, so they need no pause, no yt-dlp
  and no working link ([ADR-0022](adr/0022-archive-first.md)). A run with several videos first looks for
  all of them with `ports.ArchiveSearch`, 100 per search. `app.ArchivedVideos` does the same for `jobs add`,
  the bot's preview and `app.Observer`. Where different videos can share an identifier, the item's source is
  compared too ([ADR-0004](adr/0004-internet-archive-format.md)).
- The page of a video is read once per run. The download gets that metadata (`ports.ProbedDownloader`) while
  it is at most 15 minutes old.
- Right before its first upload every run asks for the item once more, because the download may have taken hours.
  The rules for who may see a video are applied again to the metadata that came with it, and the item name is
  compared ([ADR-0018](adr/0018-login-sessions-and-access.md)).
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
  work directory, removed when the attempt returns, whether it succeeded or not. What a killed run
  left behind is removed by the next `serve` or `archive`, which recognizes it by its free lock
  ([ADR-0021](adr/0021-work-directory-leftovers.md)).
- A queued job records every file in its options before it sends it (`app.UploadProof`). After an
  interruption or a verify timeout it compares the item with that journal and either finishes it, asks
  again later or blocks ([ADR-0014](adr/0014-interrupted-upload-recovery.md)). The next attempt does so
  before it asks the video's site. For this, `info.json` is uploaded first and media last. The journal
  also keeps what was archived next to the video and what is missing, because the attempt that finds the
  item complete fetched nothing itself.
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
  worker, right before the site of the second one is contacted. `ytdlp.Runner` keeps
  `rate_limit.sleep_requests` between any two of its runs for one site. A bot check or rejected access
  keys stop new work: videos not yet started are reported as `blocked`, unless they are archived
  already. So does a refusal to create an item, unless this run has already archived a video. While
  other videos are in progress, only the second refusal counts, because the first may concern one item. A
  disk of which not even the reserve is free stops the run too; that is checked before the site is asked.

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

`app.Dispatcher` leases one durable job, runs it, renews the lease and writes every pipeline
transition. Before the pause between two videos, and also while the site is paused after a bot check, it
lets `Archiver.Settled` finish a job for which archive.org alone knows the outcome. `serve` starts one
dispatcher per video worker (`threads.downloads`) and one per live worker (`threads.live`), because a
stream can run for days. Failed jobs receive exponential backoff and a jittered retry time. A bot check is
answered once per job with a fitting stored login (`access.Guard`,
[ADR-0018](adr/0018-login-sessions-and-access.md)). When that does not help, the site is paused and the next
attempt gets a longer delay between its requests. With routes, only the route rests while another one is left.
`ports.BotCheckRecovery` is unused.

`route.Gate` (`internal/core/route`, [ADR-0023](adr/0023-network-routes.md)) is the only place that permits the use of a
route, and `route.Allowed` is its whole policy. `ytdlp.Runner` asks it before every run and gives yt-dlp the address of
a loopback proxy (`routefront`) that ends with the run; the program's own requests to video sites use `Gate.Transport`.
`routeproxy` connects through the owner's proxies, `routewg` through a WireGuard server, whose TCP/IP (`userstack`) runs inside the
program, and `routeovpn` through an `openvpn` that it starts and supervises, with sockets bound to its device. Both VPNs share
`tunnelroute`, which opens tunnels and gives them up, and `tunneldns`, the DNS client. `routeshare` lets a command beside the server use its tunnel. `domain.RouteTicket` keeps a video on one route. Uploads and the other
services have HTTP clients of their own, which do not know the gate. `wire/routes.go` builds the one gate of the process
and refuses every proxy on Google Colab.

`app.PauseNotices` is shared by the dispatchers and the observer. It tells every chat with waiting jobs
once that a site is paused, through `ports.PauseNotifier`, and that the queue goes on when the first
video gets past the check. The row in `site_cooldowns` is deleted at that moment, by one caller only, so
the end is told once also after a restart or with several servers.

`app.PauseSweep` is shared as well. At a pause it looks for all waiting videos of the site on archive.org
together and moves the others behind the pause with one change (`ports.JobPostpone`), instead of leasing every
job ([ADR-0022](adr/0022-archive-first.md)). `PauseNotices.Run` tells the chats about a pause that began before
the server; a mark in `site_cooldowns` (`ports.PauseMarkStore`) remembers that they know.

`app.QueueHold` is shared by these workers. Rejected access keys, an unusable cookies file and a full disk are
problems of the server, so they stop all video workers instead of failing one job after the other
([ADR-0010](adr/0010-job-state-machine.md)). `jobErrorKind` gives every outcome a stable name; the
command line and the bot explain it in the user's language (`locales/<lang>.problems.json`). A job
that goes back to the queue for a minute or more updates its message in the chat.

A spam verdict of archive.org is another hold, and the job store keeps it (`ports.UploadHolds`). `iarchive.Client` sends
nothing meanwhile, whoever asks, while streams are still recorded ([ADR-0013](adr/0013-live-recording-pipeline.md)).
`app.HoldDesk` describes it for every interface, and `app.HoldWatch` tells the administrators and warns before the disk
is full.

What yt-dlp leaves out of a successful call, such as a subtitle that cannot be fetched, is an
`EventWarning` of `archive` and a warning in the log of `serve`, `jobs add` and `channels add`.
Requests to video sites that YT2Aorg makes itself, the channel feeds and the chat images, use the
configured proxy or the routes like yt-dlp does.

`app.Observer` reads the persistent channel registry, conditional `ports.ChannelFeed` results and
yt-dlp section backfills. It records public video observations before queuing, applies interval or
cron schedules, quiet hours, publication delay and daily caps, and checks Internet Archive before
creating a new job. The RSS adapter only parses bounded Atom data; all queue policy remains in the
core. A channel discovered during a scan is processed by the same `Dispatcher` and shared
`Archiver` as a manually submitted link.

Live jobs use `app.LiveArchiver` and `ports.LiveRecorder` instead of the normal one-file pipeline. The
recorder runs yt-dlp and ffmpeg and stream-copies the broadcast into Matroska segments
([ADR-0013](adr/0013-live-recording-pipeline.md)); it delivers closed segments in order. Each one is
entered in `live_segments`, judged by the access rule in `internal/core/app/live_access.go`, uploaded,
verified, marked as uploaded and only then deleted. `ports.Archive.Present` asks once before an upload;
`Verify` waits only after it. A segment that cannot be uploaded moves to `held/` in the job's work
directory, so an archive outage or rejected keys do not end the recording. `.yt2aorg-live.json` in the
same directory keeps what the ledger cannot: access answers, proved coverage, item ownership and
whether the stream is completely recorded. `app.LiveDisk` applies the reserve and the storage cap
together with the claims of ordinary downloads. Rules for names, published addresses and doubtful items
are the same functions that `app.Archiver` uses.

When the stream is over and its footage and chat are archived, `ports.DetailsFetcher` fetches `info.json`, the
description and the thumbnail once, with the final metadata. If the video is gone or closed by then, the last
answer of the public page is used, and the thumbnail that was fetched after the first segment
(`internal/core/app/live_details.go`).

The live side-file stage parses only `live_chat.json` records published in the broadcast. The
`livechat` core writes escaped offline HTML and a path-safe avatar zip; the avatar adapter downloads
only referenced image hosts with same-host redirects, timeouts and byte limits.

`bot.Bot` holds bot commands, preview state, allowlisting and progress-message throttling
behind `ports.TelegramClient`. `internal/adapters/telegram` is only the Telegram HTTP transport:
token loading, Bot API conversion, document download, long polling and secret-verified webhooks.

## Interfaces

The bot and the web interface call the same use cases. Each takes an `app.Actor`, the person on whose behalf
something happens, and decides about role and ownership itself. The zero `Actor` may do nothing.

| Use case | What it owns |
|---|---|
| `Intake` | links → preview → jobs: lookup places, limits per user, the queue lock. One instance for all interfaces |
| `PreviewBoard`, `ChannelBoard` | lookups that run in the background and survive a lost connection |
| `JobDesk`, `ChannelDesk` | see and control jobs and channels |
| `WebAccess` | login links and sessions |
| `Readiness`, `SetupDesk` | what the server needs; the gate in front of the workers |
| `KeysDesk` | checks, stores and uses new archive.org keys; there is no way to read them |
| `ServerView`, `SettingsDesk` | overview, notices, configuration without secrets |
| `ProgressHub` | latest progress of running jobs, changes for event streams |

`internal/adapters/web` translates between HTTP and these use cases. Its answers carry codes; the page has the
texts. `testdata/contract` holds one request and answer per case, which the Go tests and the fake server of the
page both use. See [ADR-0015](adr/0015-web-interface.md) for the order of the checks and the threat model.

Adapters report transfer progress with `ports.ReportProgress(ctx, …)`. The hub puts the receiver into the context of
a run, so ports and the dispatcher know nothing about it.

## Deployment tracks

ADR [0002](adr/0002-hexagonal-two-tracks.md) plans two tracks that share the core. The self-hosted
`yt2aorg serve` is now backed by the SQLite queue and a local worker pool; the workers share one
`Archiver`, storage/data-cap claims, upload limiter and site cooldown. The serverless control plane
does not exist yet. See [deployment](deploy/README.md) for installation options.
