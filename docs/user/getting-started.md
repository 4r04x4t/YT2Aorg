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

The program is then in `~/.local/bin`, or in `/usr/local/bin` when you are root. If the shell answers
`command not found`, it does not look into `~/.local/bin` yet. Logging out and in again often solves that. This line
does it at once, for the window in which you type it; put it at the end of `~/.profile` to keep it:

```bash
export PATH="$HOME/.local/bin:$PATH"
```

Run the installation command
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

A playlist, a channel or several links need a collection:

```bash
yt2aorg archive --collection opensource_movies "https://www.youtube.com/@example/videos"
```

Without `--collection` such a run is refused before anything is downloaded, and the message names what
you can use. `--dry-run` shows the plan without one.

The plan of a channel or a long list costs little: YT2Aorg lists the videos, looks for them on archive.org
and reads the page of the first one that is not there yet. The others are named with their titles.
`--plan-details` reads all pages. That takes as many requests to the site as archiving, about seven per
video, and the same pauses, so YouTube may ask for a bot check before you have archived anything.

Reading a large channel takes some minutes. During the run each line begins with the place of the video, as in
`[41/93]`, and a line tells how long the pause before the next video is.

### Choosing a collection

| Collection | When |
|---|---|
| `test_collection` | For a try. Archive.org removes most items after 30 days. |
| `opensource_movies` | Archive.org's public collection, for videos that are meant to stay. For audio it is `opensource_audio`. |
| your own collection | For many videos that belong together. Archive.org creates one on request once you have at least 50 items there. |

So the first videos of everybody go to a public collection. Archive.org explains it in
[Collections: a basic guide](https://help.archive.org/help/collections-a-basic-guide/). A single video
without `--collection` goes to the public collection by itself. You can set a default with `collection`
in `config.yaml`.

Channel links (also a bare `@handle`) cover the Videos, Shorts and Live tabs by default; choose
others with `--sections videos,shorts,streams,playlists,podcasts,releases,courses,posts` or
`--sections all`. A video link that also names a playlist (`&list=`) archives just that video.

A list of links, one per line (`#` starts a comment):

```bash
yt2aorg archive --collection my_collection --batch-file links.txt
```

Of a large channel you can take a part at a time. This archives the next 20 videos that archive.org does not have yet,
and the same command goes on with the next ones:

```bash
yt2aorg archive --collection my_collection --limit 20 "https://www.youtube.com/@example"
```

Comments and the chat of finished streams are archived only when you ask for them:

```bash
yt2aorg archive --comments top --chat messages <link>
```

See [Comments and chat replays](comments-and-chat.md).

### What happens

- Videos already on archive.org are **skipped** at once (nothing is downloaded, and YouTube is not even
  asked), also when the video no longer exists on its site. If an item exists but has
  no video file (for example an interrupted upload of yours), it is reported; rerun with
  `--fill-incomplete` to complete it. An item that holds only a part of the video is reported too: the first
  segments of a recording, or one of two files after `--streams separate`. The job that began it can complete
  it, see [below](#run-as-a-service). In a list of more than three videos, a lone separate file is not noticed.
- The item is looked at once more right before the upload. If somebody, such as your own server, has archived
  the video meanwhile, nothing is sent.
- archive.org can need hours to list what it has received. If you run the same command again before that, it says so and
  sends nothing a second time. Run it once more later. If the item still lacks files after a day, run
  `yt2aorg jobs retry <item identifier>`, for example `youtube-dQw4w9WgXcQ`, and then the command again.
- A queued job whose upload was interrupted finishes the same item by itself and adds only what is
  missing. It changes an existing item only when its own record proves that it created the item.
  Otherwise the job is **blocked** and shows the item. Open it; if it
  is yours, run `yt2aorg jobs retry --item-is-mine <job-id>`, if not, `yt2aorg jobs cancel <job-id>`.
- Direct links and unknown sites have no video IDs, so the item is named after the file: two
  different files called `video.mp4` both want the item `generic-video`. The second one is reported
  as **blocked** with the address the item came from. It is not archived and nothing is overwritten.
  The same happens when you archive a link again and its address has changed. If the address has a
  private part that is not published, such as `player.php?token=…`, YT2Aorg cannot tell whether the
  item holds this video or another one, and says so: open the item and compare.
- Your Internet Archive keys are checked before the first download. If archive.org rejects them, or
  does not let your account upload to the collection, the run stops with the reason instead of
  downloading every video for nothing.
- A video whose size the site does not tell may use all the free space (less `reserve`, and within
  `max_work` and `data_cap`). If it is larger than that, the download is stopped and reported.
  Streams that arrive in pieces (HLS) or as separate video and audio need the space twice.
- Each video is downloaded at the **best quality, without conversion**, uploaded right away,
  verified and **deleted before the next one starts**, so the disk only ever holds one video.
- A subtitle or thumbnail that cannot be fetched is left out with a warning. A video with a missing
  part is never uploaded; it is tried again. Joining separate video and audio needs ffmpeg; without
  it, set `streams: separate`.
- A direct link to a media file is refused when the name of the item would repeat a signature or token
  of the link. Give the address of the page that shows the video instead.
- The item uses tubeup's format: identifier `youtube-<id>`, the video, `info.json` (with your IP
  address removed), description, thumbnail and subtitles.
- A video from any site is archived, on the command line, in the queue and in the bot, when everyone who
  has its link can watch it. Most sites do not say who may see a video; it counts as open when it can be
  watched without a login.
- Age-restricted videos and those behind a login need a login that you provide. Members-only, premium
  and private videos are skipped, unless an administrator chooses otherwise per channel. See
  [Videos that need a login](login-sessions.md).
- If the site asks to confirm that you are not a bot, the run stops politely. One line says how many videos
  were not started. Wait one to two hours and run the same command again: it goes on where it stopped. Or give
  the links to the server with `yt2aorg jobs add`; it waits by itself.
- If the disk is so full that not even `reserve` is free, the run stops at the first video.
- When you press Ctrl+C, the files on your computer are deleted, and the last lines say what is on
  archive.org already and how to go on. In most cases you run the same command again. When the upload
  had begun, add `--fill-incomplete`.

### Exit codes

| Code | Meaning |
|---|---|
| 0 | every video was archived or skipped on purpose |
| 1 | the command could not run (bad option, configuration, missing yt-dlp) |
| 3 | at least one video failed, is blocked or is left for later; for `check` and `setup`: a required part is missing |

The code does not say why. The last lines of the output do, and with `--json` the line of the type `end`. A stopped
`yt2aorg serve` ends with 0. All reasons are in [Why it stops, and when it goes on](why-it-stops.md).

## Language

Messages are in English or Hungarian. YT2Aorg follows `--lang en|hu`, then `YT2AORG_LANG`, then
your system locale (`LANG`). `--help` and the log of the server are always in English. `jobs list --state` takes
the English names of the states and those that the list shows. The marks `[ok  ]`, `[warn]` and `[FAIL]` of `yt2aorg check` are English, too, because scripts
look for them. Other programs do better with `--json`, which `check`, `archive`, `jobs run` and `jobs restore` have: it
prints one JSON object per line, in which `status` and `reason` are the same in every language.

## Options

See `yt2aorg archive --help` and [Configuration](../config.md) for `config.yaml` (caps, threads,
rate limits, proxy, RAM disk).

## Run as a service

The server works through the persistent job queue, watches channels and runs the web interface and the Telegram bot.
Try it in a terminal; `Ctrl+C` stops it:

```bash
yt2aorg serve
```

It prints what is ready and why the bot is off when it is. When your keys or a tool are missing, it starts all the same
and its queue waits until the setup is complete.

For the [web interface](web-interface.md), run `yt2aorg web login` in a second window and open the link it prints. There
you can enter the archive.org keys, add videos and channels and watch the progress. You can also give the server work
from the second window:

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
not used. On Linux and FreeBSD, `sudo yt2aorg web login` then prints a link to the web interface of the
service. See the [install script page](../deploy/install-script.md#service-installation) for
updates and for running commands as the service, the [server guide](../deploy/server.md) for paths
and control commands, and the [Telegram](telegram-bot.md) and [channels](channels.md) guides next. A server
that you have started by hand so far, or that runs an older version, is moved as described in
[Upgrading a server](../deploy/upgrade.md).

The server opens `<data>/jobs.sqlite` by default and uses `threads.downloads` local workers. It
renews each worker's lease and recovers interrupted jobs after the lease expires, uploads included.
Stop it with the service manager or SIGINT/SIGTERM; its active jobs are released for another worker.

Live streams have `threads.live` workers of their own (1 to 4, default 1). `yt2aorg jobs add` accepts
running and scheduled streams too; a scheduled one starts by itself.

If archive.org rejects the server's keys, the configured cookies file is missing or the disk is full, the queue
waits instead of failing one video after the other. The log, `yt2aorg jobs list` and the bot say what to
repair; the jobs then continue by themselves.

Inspect and control jobs without stopping the server. On Linux, FreeBSD and Windows these commands
see the queue of the account that runs them, so
[run them as the service](../deploy/install-script.md#commands-for-the-service) when it is installed:

```bash
yt2aorg jobs list
yt2aorg jobs show <job-id>
yt2aorg jobs retry <job-id>
yt2aorg jobs cancel <job-id>
```

To cancel many jobs at once, for example a channel that was added by mistake, choose them by their state or by a part of
their address. The command says how many there are and asks first:

```bash
yt2aorg jobs cancel --state queued
yt2aorg jobs cancel --query twitch.tv
```

When the collection was wrong, this gives all waiting and refused jobs of one collection another one:

```bash
yt2aorg jobs change-collection wrong_name opensource_movies
```

To work through the queue without a server, bot or web interface, and then end, use `yt2aorg jobs run`, see
[Without a server](../deploy/server.md#without-a-server).

`jobs list` begins with the totals and shows what runs, what comes next, and what is blocked or waits for a login; jobs
that have ended follow. It shows 50 jobs and says how many more there are.

When a job failed or was cancelled after it had uploaded a part of a video, `jobs add` with the same link does
not say that the video is archived. It names the job; `yt2aorg jobs retry <job-id>` adds the rest.

Use `--state`, `--user`, `--query`, `--limit` and `--offset` with `jobs list`. `--config` selects a
different `config.yaml` for both `serve` and `jobs`.
