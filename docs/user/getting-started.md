# Getting started

## 1. Install

On Linux, macOS and FreeBSD, run this one command in a terminal:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sh
```

It shows what it will do and asks once before it installs or changes anything. Then it

1. installs missing system packages such as ffmpeg (it may ask for your password),
2. gets the program. No release has been published yet, so it builds the program from source; this
   takes 5 to 15 minutes on a small server and needs 1.5 GB of free disk space, which it frees again,
3. installs yt-dlp and Deno and asks for your archive.org keys, as described in [Set up](#2-set-up),
4. ends with a list of what is ready and what is missing.

The program is then in `~/.local/bin`, or in `/usr/local/bin` when you are root. Run the same command
again to update; your settings, keys, queue and downloads stay. A restart of the server cuts off live
recordings, so a running one restarts only for a new version or new keys, and the plan tells you before.

You trust this repository when you pipe its script into a shell. To look at it first, see
[Read the script first](../deploy/install-script.md#read-the-script-first). That page also lists all
options and explains error messages.

### Windows, or with your own Go

You need [Go](https://go.dev/dl/) 1.27 or newer; `go version` shows yours.

```bash
go install github.com/4r04x4t/YT2Aorg/cmd/yt2aorg@main
```

Write `@main`, not `@latest`: the latter selects the old `v0.1.0` tag, whose server crashes.
The program is now in `~/go/bin` (`%USERPROFILE%\go\bin` on Windows). If the next command is not
found, add that directory to your `PATH`; on Linux, macOS and FreeBSD:

```bash
export PATH="$PATH:$(go env GOPATH)/bin"
```

```bash
yt2aorg version
```

A build made this way calls itself `dev`. Repeat `go install` to update.

To install it as a [service](#run-as-a-service) on Windows, build it in a checkout instead, which also
needs Git:

```powershell
git clone https://github.com/4r04x4t/YT2Aorg.git
cd YT2Aorg
go build -o bin\yt2aorg.exe ./cmd/yt2aorg
```

The program is then in `bin`.

## 2. Set up

The one-command installer has already done this, unless you left out the keys. Otherwise, or to change
the keys later:

```bash
yt2aorg setup
```

This installs yt-dlp and Deno (checksum-verified) into YT2Aorg's own `bin` directory, asks for
your Internet Archive S3 keys from <https://archive.org/account/s3.php> (the secret is not shown
while you type) and stores them in `~/.config/internetarchive/ia.ini`, readable only by you.
ffmpeg comes from your system's package manager; `setup` tells you the command. On FreeBSD, install
Python first (`pkg install python3`), because yt-dlp needs it there, and Deno with
`pkg install deno`. `setup` ends with "yt2aorg is ready." or with what is still missing.

For scripts and containers:

```bash
IA_ACCESS_KEY_ID=… IA_SECRET_ACCESS_KEY=… yt2aorg setup --non-interactive --save-keys
```

Check everything at any time:

```bash
yt2aorg check
```

## 3. Archive

Try a dry run first; it shows the item and metadata that would be uploaded. It works without keys.
Keep the quotes: some shells treat `?` and `&` in a link specially.

```bash
yt2aorg archive --dry-run "https://www.youtube.com/watch?v=WhWc3b3KhnY"
```

Then archive for real. The last lines show the archive.org page:

```bash
yt2aorg archive "https://www.youtube.com/watch?v=WhWc3b3KhnY"
```

A playlist, a channel or several links need a collection of your own:

```bash
yt2aorg archive --collection my_collection "https://www.youtube.com/@example/videos"
```

Without `--collection` such a run is refused before anything is downloaded.

Channel links (also a bare `@handle`) cover the Videos, Shorts and Live tabs by default; choose
others with `--sections videos,shorts,streams,playlists,podcasts,releases,courses,posts` or
`--sections all`. A video link that also names a playlist (`&list=`) archives just that video.

A list of links, one per line (`#` starts a comment):

```bash
yt2aorg archive --collection my_collection --batch-file links.txt
```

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
| 3 | at least one video failed or is blocked; for `check` and `setup`: a required part is missing |

## Language

Messages are in English or Hungarian. YT2Aorg follows `--lang en|hu`, then `YT2AORG_LANG`, then
your system locale (`LANG`).

## Options

See `yt2aorg archive --help` and [Configuration](../config.md) for `config.yaml` (caps, threads,
rate limits, proxy, RAM disk).

## Run as a service

The server works through the persistent job queue, watches channels and runs the Telegram bot. It
needs yt-dlp and your keys, so finish `yt2aorg setup` first. Try it in a terminal; `Ctrl+C` stops it:

```bash
yt2aorg serve
```

It prints what is ready and why the bot is off when it is. In a second terminal, give it work:

```bash
yt2aorg jobs add --collection my_collection "https://www.youtube.com/watch?v=WhWc3b3KhnY"
```

To keep it running and start it with the computer, install the native service. Linux (systemd or
OpenRC) and FreeBSD:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sudo sh -s -- --service
```

macOS, as yourself and without `sudo`:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sh -s -- --service
```

Windows, in an elevated PowerShell in your checkout:

```powershell
powershell -ExecutionPolicy Bypass -File deploy\install.ps1 -Binary bin\yt2aorg.exe -Service
```

The service has its **own keys file**, and on Linux, FreeBSD and Windows also its own account, home
and tools. The installer runs the guided setup once more for it; the keys you saved for yourself are
not used. See the [install script page](../deploy/install-script.md#service-installation) for
updates and for running commands as the service, the [server guide](../deploy/server.md) for paths
and control commands, and the [Telegram](telegram-bot.md) and [channels](channels.md) guides next.

The server opens `<data>/jobs.sqlite` by default and uses `threads.downloads` local workers. It
renews each worker's lease and recovers interrupted jobs after the lease expires. Stop it with the
service manager or SIGINT/SIGTERM; its active jobs are released for another worker.

Inspect and control jobs without stopping the server. On Linux, FreeBSD and Windows these commands
see the queue of the account that runs them, so
[run them as the service](../deploy/install-script.md#commands-for-the-service) when it is installed:

```bash
yt2aorg jobs list
yt2aorg jobs show <job-id>
yt2aorg jobs retry <job-id>
yt2aorg jobs cancel <job-id>
```

Use `--state`, `--user`, `--query`, `--limit` and `--offset` with `jobs list`. `--config` selects a
different `config.yaml` for both `serve` and `jobs`.
