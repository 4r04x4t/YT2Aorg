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
Setup also creates a private encryption key for proxy credentials and imported cookie sessions.

Manage proxies without exposing authentication in shell history or the process list:

```bash
yt2aorg proxies add socks5h://proxy.example:1080 --label home --site youtube.com --auth
yt2aorg proxies list
yt2aorg proxies test <proxy-id>
```

With `--auth`, YT2Aorg prompts for the username and password; it stores the credentials encrypted.
Import your own Netscape-format cookie file into the same encrypted store:

```bash
yt2aorg sessions add cookies.txt --name personal --site youtube.com --age-verified
yt2aorg sessions list
```

Site scopes are hostnames, not URLs. Common YouTube aliases such as `youtu.be`,
`www.youtube.com` and `music.youtube.com` are normalized to `youtube.com`.

The cookie file is validated, encrypted at rest and only materialized as a private temporary file
for an individual yt-dlp call. Standalone archives, new CLI-queued jobs and watched channels use
the local owner's eligible sessions and site-scoped proxies; Telegram jobs use their submitting
user's records. For standalone archives, explicit `--cookies` or `--proxy` flags override the
corresponding stored access. For `jobs add`, those flags apply during link resolution only;
queued work uses the server's runtime configuration and stored access.
Queued jobs skip members-only or authentication-required content, even when
`include_members_only` is enabled, until per-channel publication authorization is implemented.
Live jobs check access before recording and again before publishing each segment or chat file.
Those checks cannot detect a temporary restriction between checks, and access may change after a
check, so restricted content could still be published. Do not enable live recording when that
risk is unacceptable.
On restart, saved pending segments are uploaded before recording resumes from the live edge.
Untracked segment files stop the retry for manual recovery instead of being overwritten; the
recording may have gaps around an interruption.
Live recording requires a single format containing both video and audio. Sources offering only
separate streams cannot currently be recorded.
Content marked private or unavailable at the applicable checks is skipped rather than published.
Age-restricted jobs require age-verified access.
Bot-check failures cool credentials down so the next retry can fail over; session and proxy
cooldowns survive a service restart. Recognized source-network timeouts cool down the selected
proxy without penalizing the cookie session. If all eligible proxies are cooling down, queued
jobs wait for the first to recover without spending another retry. Existing ownerless CLI jobs and
watched channels are not automatically reassigned. Age-restricted jobs also wait for a cooling
age-verified session rather than requesting new cookies prematurely. After a session bot check,
queued retries wait for a cooling eligible session rather than attempting anonymously.
Sessions pinned to a proxy never switch proxies automatically. If a pin is unavailable, another
eligible session can be selected with its own proxy; otherwise the job waits for recovery or reports
an unavailable pin. An explicitly supplied proxy still overrides the stored pin.

An earlier development version used the same owner ID for local credentials and Telegram user 1.
On upgrade, those ambiguous records are quarantined, not deleted or used. Inspect them with
`yt2aorg proxies list --legacy` or `yt2aorg sessions list --legacy`. After confirming the original
owner, restore each with `yt2aorg proxies recover-legacy <id> --owner local` or
`yt2aorg sessions recover-legacy <id> --owner telegram-1`, choosing `local` or `telegram-1` as
appropriate. Restore a pinned proxy and its session to the same owner.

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

### What happens

- Videos already on archive.org are **skipped** (nothing is downloaded). If an item exists but has
  no video file (for example an interrupted upload of yours), it is reported; rerun with
  `--fill-incomplete` to complete it.
- Each video is downloaded at the **best quality, without conversion**, uploaded right away,
  verified and **deleted before the next one starts**, so the disk only ever holds one video.
- The item uses tubeup's format: identifier `youtube-<id>`, the video, `info.json` (scrubbed of
  private addresses, cookies, signed media links and request credentials), description, thumbnail
  and subtitles.
- Members-only videos are skipped by default; standalone `--include-members-only` requires member
  credentials and permission to publish the content.
  Age-restricted videos need `--cookies` from an age-verified account. If the site asks to confirm
  you are not a bot, the run stops politely and tells you what to do.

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
