# Getting started

## 1. Install

Linux, macOS, FreeBSD:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/install.sh -o install.sh
```

```bash
sh install.sh
```

Windows: see [the install script page](../deploy/install-script.md). Or build from source with Go
1.27+: `make build` (the binary is `bin/yt2aorg`).

## 2. Set up

```bash
yt2aorg setup
```

This installs yt-dlp and Deno (checksum-verified) into YT2Aorg's own `bin` directory, asks for
your Internet Archive S3 keys from <https://archive.org/account/s3.php> (the secret is not shown
while you type) and stores them in `~/.config/internetarchive/ia.ini`, readable only by you.
ffmpeg comes from your system's package manager; `setup` tells you the command.

For scripts and containers:

```bash
IA_ACCESS_KEY_ID=… IA_SECRET_ACCESS_KEY=… yt2aorg setup --non-interactive --save-keys
```

Check everything at any time:

```bash
yt2aorg check
```

## 3. Archive

Try a dry run first; it shows the item and metadata that would be uploaded:

```bash
yt2aorg archive --dry-run https://www.youtube.com/watch?v=WhWc3b3KhnY
```

Then archive for real:

```bash
yt2aorg archive https://www.youtube.com/watch?v=WhWc3b3KhnY
```

A playlist, a channel or several links need a collection of your own:

```bash
yt2aorg archive --collection my_collection https://www.youtube.com/@example/videos
```

Channel links (also a bare `@handle`) cover the Videos, Shorts and Live tabs by default; choose
others with `--sections videos,shorts,streams,playlists,podcasts,releases,courses,posts` or
`--sections all`. A video link that also names a playlist (`&list=`) archives just that video.

A list of links, one per line (`#` starts a comment):

```bash
yt2aorg archive --collection my_collection --batch-file links.txt
```

Comments and the chat of finished streams are archived only when you ask for them:

```bash
yt2aorg archive --comments top --chat messages <link>
```

See [Comments and chat replays](comments-and-chat.md).

### What happens

- Videos already on archive.org are **skipped** (nothing is downloaded). If an item exists but has
  no video file (for example an interrupted upload of yours), it is reported; rerun with
  `--fill-incomplete` to complete it.
- Queued video jobs block rather than automatically resuming into an existing item when the previous
  attempt's ownership cannot be verified. Inspect the item and resolve it manually; retrying stays
  blocked while it exists. Automatic interrupted-upload recovery requires a future ownership check.
- Direct links and unknown sites have no video IDs, so the item is named after the file: two
  different files called `video.mp4` both want the item `generic-video`. The second one is reported
  as **blocked** with the address the item came from. It is not archived and nothing is overwritten.
  The same happens when you archive a link again and its address has changed, for example because it
  contains a new signature: compare the two addresses to see whether it is the same video.
- Your Internet Archive keys are checked before the first download. If archive.org rejects them, or
  does not let your account upload to the collection, the run stops with the reason instead of
  downloading every video for nothing.
- A video whose size the site does not tell may use all the free space (less `reserve`, and within
  `max_work` and `data_cap`). If it is larger than that, the download is stopped and reported.
  Streams that arrive in pieces (HLS) or as separate video and audio need the space twice.
- Each video is downloaded at the **best quality, without conversion**, uploaded right away,
  verified and **deleted before the next one starts**, so the disk only ever holds one video.
- The item uses tubeup's format: identifier `youtube-<id>`, the video, `info.json` (with your IP
  address removed), description, thumbnail and subtitles.
- Members-only videos are skipped; age-restricted videos need `--cookies` from an age-verified
  account; if the site asks to confirm you are not a bot, the run stops politely and tells you
  what to do.
- Videos marked `private` or `needs_auth` are blocked, even with cookies or
  `--include-members-only`, because public access cannot be established. Ordinary videos with
  missing or unlisted availability are not automatically blocked. For direct CLI archives,
  `--include-members-only` still permits members-only videos without per-channel ownership
  verification; use it only when you have permission to publish. Queued jobs require explicit
  `public` availability and never publish members-only content, even when that option is configured.
  They also check the downloaded metadata before upload. This conservatively blocks unlisted
  content and sources that omit availability; it cannot detect every access change during download.

### Exit codes

| Code | Meaning |
|---|---|
| 0 | every video was archived or skipped on purpose |
| 1 | the command could not run (bad option, configuration, missing yt-dlp) |
| 3 | at least one video failed or is blocked |

## Language

Messages are in English or Hungarian. YT2Aorg follows `--lang en|hu`, then `YT2AORG_LANG`, then
your system locale (`LANG`).

## Options

See `yt2aorg archive --help` and [Configuration](../config.md) for `config.yaml` (caps, threads,
rate limits, proxy, RAM disk).

## Run as a service

The persistent queue is available through:

```bash
yt2aorg serve
```

The server opens `<data>/jobs.sqlite` by default and uses `threads.downloads` local workers. It
renews each worker's lease and recovers interrupted jobs after the lease expires. Stop it with the
service manager or SIGINT/SIGTERM; its active jobs are released for another worker.

Inspect and control jobs without stopping the server:

```bash
yt2aorg jobs list
yt2aorg jobs show <job-id>
yt2aorg jobs retry <job-id>
yt2aorg jobs cancel <job-id>
```

Use `--state`, `--user`, `--query`, `--limit` and `--offset` with `jobs list`. `--config` selects a
different `config.yaml` for both `serve` and `jobs`.
