# Self-hosted server

`yt2aorg serve` runs the durable SQLite queue and local worker pool. The bot and `yt2aorg jobs`
commands use that same queue.

Videos and live streams have separate workers: `threads.downloads` for videos and `threads.live`
(default 1, at most 4) for streams. A stream therefore neither waits behind queued videos nor holds
them up. One live worker records one stream at a time; raise `threads.live` when streams overlap.

## Install a service

One command installs everything on Linux (systemd or OpenRC) and FreeBSD: missing packages, the
program, the service and its guided setup. It shows its plan and asks first, see
[One command](install-script.md#one-command):

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sudo sh -s -- --service
```

macOS installs a LaunchAgent for the current user and must not run through `sudo`:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sh -s -- --service
```

Windows requires an elevated PowerShell prompt. No release has been published yet; until then build
the program in a source checkout and add `-Binary bin\yt2aorg.exe`, see
[From source](install-script.md#from-source):

```powershell
powershell -ExecutionPolicy Bypass -File deploy\install.ps1 -Service
```

To install only a program that you built yourself, use `sudo sh deploy/install.sh --service --binary
bin/yt2aorg` in the checkout.

`--no-setup` / `-NoSetup` can skip the guided tool and Internet Archive key setup. Use it only when
the service home has already been prepared, or finish setup before relying on queued uploads.

The service profiles use:

| Platform | Service | YT2AORG_HOME |
|---|---|---|
| systemd | `yt2aorg.service` | `/var/lib/yt2aorg` |
| OpenRC | `yt2aorg` | `/var/lib/yt2aorg` |
| FreeBSD `rc.d` | `yt2aorg` | `/var/db/yt2aorg` |
| macOS launchd | `org.yt2aorg.server` | `~/Library/Application Support/yt2aorg` |
| Windows SCM | `YT2Aorg` | `C:\ProgramData\YT2Aorg` |

A server that you started by hand has its data somewhere else, normally in `~/.local/share/yt2aorg`.
[Upgrading a server](upgrade.md) says how to move it, and what to do before you replace an older version.

### What the server needs

At startup the command prints every readiness check. These parts are required:

- yt-dlp, and ffmpeg unless `streams: separate` is set
- the Internet Archive keys; whether archive.org accepts them shows with `yt2aorg check`, or when the
  first job runs
- a work directory that can be written
- the cookies file, if one is configured
- on a new installation with the web interface also Deno, which YouTube needs

When one is missing, the server starts with the web interface only: the queue is paused, the page
**Finish the setup** shows what is missing and the command that fixes it, and the queue starts by itself
when everything is there. With `web.enabled: false` nobody could do that, so the server refuses to run
instead.

A full disk is no missing part. With less free space than `reserve` the server starts, and the queue is on
hold until there is room; videos that are downloaded already are still uploaded. The queue is also on hold
while archive.org rejects the keys or the cookies file cannot be used, and [after a spam
verdict](#archiveorg-takes-an-upload-for-spam). The web interface and the bot say so.

The first lines say whether Telegram is on, where the web interface is, how to log in and which commands add
work.

Logs for the developers, updates, a way back and a complete removal are on the page
[Looking after a server](server-care.md) ([magyarul](server-care.hu.md)).

### Accounts and folders

The Unix service account has no login shell. Directories are owner-only and the unit limits
filesystem writes, privileges, namespaces, devices and realtime scheduling.
The Windows service runs as LocalService with ACLs on only its service home. Its yt-dlp and Deno are
in `%ProgramFiles%\YT2Aorg\tools\bin`, which the service cannot change. The FreeBSD service logs to
`/var/log/yt2aorg.log`.

### Downloads on another disk

With systemd, the service may write only to `/var/lib/yt2aorg`, whoever owns the other folders. To download to
another disk, create a folder there, give it to the service, and allow it:

```bash
sudo mkdir -p /srv/yt2aorg/work
sudo chown yt2aorg:yt2aorg /srv/yt2aorg/work
sudo mkdir -p /etc/systemd/system/yt2aorg.service.d
printf '[Service]\nReadWritePaths=/srv/yt2aorg/work\n' | sudo tee /etc/systemd/system/yt2aorg.service.d/work.conf
sudo systemctl daemon-reload
```

Then write the folder into `/var/lib/yt2aorg/config.yaml` and restart the service:

```yaml
work_dir: /srv/yt2aorg/work
```

The folder must exist before the service starts. One below `/home` or `/root` does not work, because the service cannot
see them. Updates keep this setting. Without systemd, the folder, its owner and `work_dir` are enough.

## Web interface

The [web interface](../user/web-interface.md) listens on `127.0.0.1:8091`. Only the server itself can reach it. Log
in with a one-time link:

```bash
sudo yt2aorg web login
```

As root, the command finds the installed service and becomes its account before it touches its files. It
prints the link and the SSH command that brings the page to your own computer:

```bash
ssh -o ExitOnForwardFailure=yes -o ServerAliveInterval=30 -L 8091:127.0.0.1:8091 root@203.0.113.10
```

Do not open the port in a firewall. To use the web interface without a tunnel, or on a phone, put it
behind HTTPS.

**Reverse proxy on the same server.** Set the public address in `config.yaml` and restart the service:

```yaml
web:
  public_url: https://archive.example.org
```

[Caddy](https://caddyserver.com) gets a certificate by itself:

```text
archive.example.org {
	reverse_proxy 127.0.0.1:8091
}
```

For nginx, inside the `server` block of the HTTPS site:

```nginx
location / {
    proxy_pass http://127.0.0.1:8091;
    proxy_set_header Host $host;
    proxy_http_version 1.1;
    proxy_buffering off;
    proxy_read_timeout 1h;
    client_max_body_size 2m;
}
```

**Own certificate.** YT2Aorg speaks HTTPS itself and reads the files again when they change:

```yaml
web:
  listen: 0.0.0.0:8443
  public_url: https://archive.example.org:8443
  tls_cert: /etc/yt2aorg/fullchain.pem
  tls_key: /etc/yt2aorg/privkey.pem
```

The service account must be able to read both files.

**Reverse proxy on another machine or in a container.** Name its address, and let it send
`X-Forwarded-Proto: https`. Every other connection to the port is refused:

```yaml
web:
  listen: 10.0.0.5:8091
  public_url: https://archive.example.org
  trusted_proxies: [10.0.0.2]
```

A reverse proxy should not pass on a request before it has received it completely, as nginx does by default.
YT2Aorg itself ends half a request after 10 seconds and gives up waiting connections first when all 256 are
taken.

The files of the web interface are in `YT2AORG_HOME/web`: hashes of login links and sessions, no secrets.
Deleting `sessions.json` while the server is stopped logs everybody out. Two servers on one data directory
are possible; only the first one offers the web interface.

| `Web interface: off (…)` | Reason |
|---|---|
| another program already uses … | The port is taken, often by a YT2Aorg that already runs. Stop it or choose another `web.listen` |
| another running server already offers it | A second server runs on the same data directory |
| … cannot be written, or other users can open it | `YT2AORG_HOME/web` must belong to the user of the server, with mode `0700` |

A server that is complete runs on without the web interface in these cases.

## Complete setup

The installer runs setup with the service home selected. Internet Archive keys go to that home's
`ia.ini` and the service receives its path through `IA_CONFIG_FILE`. Never copy the keys into a unit,
script, registry `config.yaml` value or process argument.

For Telegram, place the token in `YT2AORG_HOME/telegram-token` with owner-only permissions, or set
`YT2AORG_TELEGRAM_TOKEN` through an owner-only `EnvironmentFile`. The systemd unit reads
`/var/lib/yt2aorg/telegram.env` (mode `0600`); that file must contain
`YT2AORG_TELEGRAM_TOKEN=...` and no quotes or additional shell syntax. On Windows, keep using the
owner-only token file rather than putting the token in the service registry environment. Add the
allowlist to `config.yaml`; see the [Telegram guide](../user/telegram-bot.md).

On Linux and FreeBSD, files that root creates in the service home, such as `telegram-token`, need
`sudo chown yt2aorg:yt2aorg FILE`, or the service cannot read them. The installer does not change
owners inside the service home; it lists such files.

## Control

| Platform | Status | Restart |
|---|---|---|
| systemd | `systemctl status yt2aorg` | `sudo systemctl restart yt2aorg` |
| OpenRC | `rc-service yt2aorg status` | `sudo rc-service yt2aorg restart` |
| FreeBSD | `service yt2aorg status` | `sudo service yt2aorg restart` |
| launchd | `launchctl print gui/$(id -u)/org.yt2aorg.server` | `launchctl kickstart -k gui/$(id -u)/org.yt2aorg.server` |
| Windows | `Get-Service YT2Aorg` | `Restart-Service YT2Aorg` |

Jobs remain usable while the service is running. The commands reach the service's queue only when they
run with its account and home, see
[Commands for the service](install-script.md#commands-for-the-service):

```bash
yt2aorg jobs list
yt2aorg jobs show <id>
yt2aorg jobs retry <id>
yt2aorg jobs cancel <id>...
yt2aorg jobs cancel --state queued --query <part of the address>
yt2aorg jobs change-collection <old> <new>
```

Telegram is optional. Jobs can be enqueued directly with the same link normalization as `archive`:

```bash
yt2aorg jobs add --collection my_collection <url>...
```

Channels and playlists are expanded before enqueueing so every durable job represents one video. A
channel section that does not exist, such as Shorts, counts as empty. A link to a running or
scheduled stream becomes a live job; a scheduled one starts at its start time. If the stream begins
earlier, add the link again: the waiting job then starts at once.

Videos that are already on archive.org get no job. The command says how many there are and names the first
ten with their items. While the server leaves YouTube alone after a bot check, a YouTube video is queued
without looking at it; a stream added at that moment is archived as a video when it has ended. The same happens to a
link that meets the bot check itself. A channel or playlist cannot be read then and is refused with the time.

A link that cannot be queued does not keep the others out. The command names each one with the reason and ends with the
exit code 3.

The command reports links that already have an unfinished job instead of queueing them twice, with
the job's ID and state. A blocked job never runs again by itself: fix the reason that is shown, then
use `yt2aorg jobs retry <id>`. It also names a failed or cancelled job that has uploaded only a part of the
video. A live job that has already recorded something stays a live job until
its recording is uploaded, also when the stream has ended in the meantime.

`--cookies` and `--proxy` of `jobs add` are used only to look up the links. They are not stored; the
server downloads with the `cookies` and `proxy` settings of its own `config.yaml`.

The commands must use the same `config.yaml` and `YT2AORG_HOME` as the server. Without `YT2AORG_HOME` they work on
the data of the account that runs them, and begin an empty queue when there is none.

`jobs cancel` stops a running job: at once from the bot, and within about two seconds from the
command line. An upload that was interrupted this way can leave an incomplete item on archive.org;
`yt2aorg jobs retry <id>` completes it. A new job for the same link cannot, because it has no record of
that upload. When you add the same link again right away, the new job waits until the old run has ended.

### Without a server

`yt2aorg jobs run` works on the queue in the foreground, one complete video after another, and ends when
nothing is left. With links, it adds them first:

```bash
yt2aorg jobs run --collection my_collection --limit 20 <url>...
```

Unlike `yt2aorg archive`, it can be stopped or cut off at any moment: the same command goes on and
finishes the upload. `--limit` counts only videos that archive.org does not have yet. `--dry-run` shows what
it would do and needs no access keys. Of more than three videos it looks only at the first one;
`--plan-details` looks at all. After a bot check it ends and says how long to wait. Until then it
does not ask that site again, also not with `--dry-run` or for the videos of a channel. It does not record
live streams, and it does not wait for the end of one.

It uses the [login sessions](../user/login-sessions.md) that are saved on this computer. A video that needs
one waits when there is none: save it with `yt2aorg sessions add cookies.txt --site <website>`, then run the
same command again. Videos for members only are left out unless you chose otherwise for their channel.

On a computer that may vanish, `--backup <directory>` keeps a copy of the queue elsewhere, for example on a
mounted cloud drive. `yt2aorg jobs restore <directory>` continues with it on another computer. The copy holds
the jobs, the watched channels and the pauses of sites. It never holds logins, the secret key, videos, or your
choices and confirmations for members-only videos: the other computer publishes no such video until somebody
confirms it there, and jobs that need a login wait until one is added there. What that computer has of its own
stays. A computer
that already has jobs keeps them and takes over the uploads that were cut off. One computer at a time can
use the copy: `restore` waits up to 5 minutes to find out whether the other one still works, and refuses
when it does. If the other one comes back later, it stops before it sends its next file. The
[Google Colab notebook](colab.md) is built on these commands.

## Interruptions, retries and waiting jobs

A stop request is graceful: the dispatcher cancels the active process, releases its lease and leaves
the persisted job runnable after restart. A stop never counts as a failed attempt, for live jobs
too. A result that was already complete is still saved.

An upload that was cut off, also by a crash or a power failure, is continued by itself. After a crash
the job becomes free when its lease ends (`server.lease`, 2 minutes by default). The server compares
the item with its own record of what it sent and adds only what is missing, so the item does not get a
second copy of the video. If the video itself is missing, it is downloaded again. A past broadcast of Twitch is
the exception: its site may have deleted it by then. A finished download of one stays in the work directory
(`yt2aorg-kept-<job ID>`) until archive.org lists the video, so you can restart or update the server while its chat is
read or its files are uploaded. When the job fails or is blocked, it stays for 30 more days. A folder of a job that is
not in the server's list, for example after a backup was restored, is never deleted; the log names it. A restart in the
middle of the download begins it anew. An upload that was
complete is finished without asking the video's site, also when the video was removed there. Details are in
[ADR-0014](../adr/0014-interrupted-upload-recovery.md).

The files that a killed run left in the work directory are deleted when `serve`, `archive` or `jobs run` starts the
next time. The log says `removed the files of an interrupted run`. Files that another running yt2aorg uses, and
live recordings, are never deleted. If the log says `files of an earlier run stay in the work directory`, they
are from a version before this one: delete them yourself when no other yt2aorg runs.

The server changes an existing item only when that record proves that the job created it. Otherwise the
job is blocked and shows the item. This happens to jobs that were interrupted before this version, and
when somebody else has archived the video or changed the item. Open the item, then decide:

```bash
yt2aorg jobs show <id>                    # shows the item and the reason
yt2aorg jobs retry --item-is-mine <id>    # it is yours: this job adds what is missing
yt2aorg jobs cancel <id>                  # it is somebody else's, or complete
```

`--item-is-mine` applies to this one job and this one item. If the item has no video yet, files of the
same name are replaced; if it has one, only missing files are added. Nothing is deleted. With
`streams: separate`, an item that holds only one of the two streams gets the other one.

A job with `streams: separate` can also stop because the item holds a stream that the site no longer
delivers. The message names the file. If the item is not complete, remove that file on archive.org and
run `yt2aorg jobs retry <id>`.

After you removed files from an item, `yt2aorg jobs retry <id>` sends them again. If the job had not seen
the file in the item yet, it first waits for archive.org to list it, up to 24 hours after the upload.

| Situation | What the server does |
|---|---|
| The database is busy or fails for a moment | Logs `job queue unavailable; retrying`, waits up to one minute between tries and keeps running. A running job goes on while its lease is valid |
| The machine slept longer than `server.lease` | The worker keeps its job unless another server process took it over |
| archive.org rejects the access keys | Stops starting videos and tries one job every 15 minutes. The log has one error with the repair, and the bot tells the user of that job. Enter correct keys in the web interface or run `yt2aorg setup`; the jobs then continue by themselves. Only with `web.enabled: false` the server must be restarted for that |
| The configured cookies file is missing or cannot be used | The same, but it looks again every minute and needs no restart once the file is back |
| Not even `reserve` is free on the disk | The same, every minute, without asking any site. It goes on when there is room again |
| A video is too large for the free space | Blocks the job at once; make room or raise `max_work`, then retry the job |
| A run fails | Retries with a growing delay, at most `server.max_attempts` times. A run that made durable progress, such as an uploaded live segment, starts the count again |
| A scheduled stream has not started | Runs again at the scheduled time, then every 5 minutes. Blocks the job 24 hours after the scheduled time, or 24 hours after the first look when that came later, for example after a retry |
| A video job finds a stream that still runs or is still being processed by the site | Looks again every 30 minutes. Blocks the job after 72 hours; a network error, a bot check or a restart in between does not start the 72 hours again |
| archive.org has not listed all uploaded files yet, or does not answer after a complete upload | Looks again after 1 to 30 minutes, without asking the video's site. 24 hours after the upload it blocks the job when a file that archive.org accepted is still not listed (only `yt2aorg jobs retry` or a retry button sends it again), or when the item is still not proven to be its own |
| The data cap of this period is used up | Runs again when the next period starts, or after you have raised `data_cap.limit` and restarted the server |
| A site asks for a bot check | Leaves the site alone for one to two hours (Twitch: 5 to 10 minutes), up to 24 hours when it happens again. The log says `queue paused` with the site and the time, and `queue goes on after a pause` when a video got through; every chat with waiting jobs is told once. `yt2aorg jobs list` shows the pause below the jobs. It survives a restart, and chats that were not told before are told then |
| A site wants fewer requests (`rate_limited`) | The same as after a bot check |
| archive.org's spam check refuses an upload | Blocks the job and starts no other one, because every further upload could make that worse. The log says `the queue is on hold`, and the web interface, `/queue` and `yt2aorg jobs list` name the job. Send archive.org's answer to info@archive.org; the queue goes on after `yt2aorg jobs retry <id>` or `yt2aorg jobs cancel <id>` |
| archive.org keeps refusing one upload, or accepts a file and does not list it | Blocks that job alone. It is sent again only after `yt2aorg jobs retry <id>` |
| archive.org is too busy during an upload | The upload waits for up to 24 hours and goes on by itself. The job says when the next try is |
| archive.org takes no new items of your account in a collection | The videos of that collection wait, and one tries again every 6 hours. `yt2aorg jobs change-collection <old> <new>` moves them to another one |
| A video needs a login | The job waits (`needs_session`) and starts by itself when a login that works is saved. While a login rests after a bot check, the job waits until it may be used again |
| yt-dlp or another program disappears | The video fails with `tool_missing` and is tried again like any other failure. `yt2aorg setup` installs it |
| The server is killed during every attempt at a video | The job fails with `attempts_exhausted`. Find out why, then retry it |
| The server is told to stop | Running jobs go back into the queue. The log and the terminal say so, and so does the message of the job in Telegram |
| The video needs more than the whole data cap | Blocks the job at once; raise `data_cap.limit`, restart the server, then retry the job |

[Why it stops, and when it goes on](../user/why-it-stops.md) lists every reason with what you can do.

These waits do not count as attempts. `yt2aorg jobs show <id>` shows the reason and the next run, and
the message of a job in Telegram says until when it is paused and why. Rejected keys do not stop live
recordings, because a recording can be uploaded later; without the cookies file no new one can start.

### archive.org takes an upload for spam

When the spam check of archive.org refuses an upload, every further one of your account can make that worse. The server
then sends nothing at all until you decide, and starts no video job. **Live streams are still recorded**, also those
that begin now, because nobody could fetch them later. Their files wait in the work directory, also over a restart, and
are never deleted unsent.

`yt2aorg jobs list`, the overview of the web interface and `/queue` name the refused upload, what waits, how much room
is left and for about how many hours. The administrators also get a Telegram message when it begins, when the room gets
less than 12 hours or 10 GB, when it is used up, and when uploads go on. The log has the same (`uploads to archive.org
are held`).

1. Send archive.org's answer to info@archive.org and ask them to allow the upload. `yt2aorg jobs show <id>` prints it.
2. When they have allowed it:

   ```bash
   yt2aorg jobs retry <id>     # the job ID, or the item identifier that the list names
   ```

   To go on without this upload: `yt2aorg jobs cancel <id>`.

Everything that waits is then uploaded by itself: a stream that is over at once, one that is still recorded together
with its next segment, at most 45 minutes later.

When the room is used up first, streams stop being recorded, and their jobs say `held_no_room`. Free disk space;
recording goes on within a minute.

## M1 release verification (owner)

Do this on a disposable test collection and test video before marking M1 ready:

1. Install the service for the target platform, confirm `yt2aorg check` reports all required tools
   and keys ready, and confirm the service status is active/running.
2. Enter the Internet Archive access/secret keys in the web interface, or let the installer ask for them;
   configure the bot token and one allowlisted private-user ID.
3. Enqueue one short owned video with `yt2aorg jobs add --collection <test_collection> <url>`, then
   enqueue another by sending its URL to the bot. Confirm both jobs end in `done` and no job is
   archived twice.
4. Confirm the bot's final reply contains the `https://archive.org/details/...` page and that the
   item has the expected media and `info.json`.
5. Repeat with one job stopped ungracefully during each visible state (`downloading`, `uploading`
   and `verifying`): wait for the state with `yt2aorg jobs show <id>`, send the platform service a
   SIGKILL/force-stop, and restart it. Within a few minutes after the lease ends, the same job must
   continue by itself. While archive.org still processes the first files, `jobs show` reports that the
   job waits; this can take longer when archive.org is busy. Confirm that the job ends in `done`, that
   no second item exists, and that the item holds exactly one video (two media files with
   `streams: separate`), one `info.json` and at most one thumbnail besides the files that archive.org
   adds. A job that ends in `blocked` fails this check.
6. Stop and restart the service while Telegram has an outstanding progress message; confirm the
   server remains running when that notification cannot be edited or sent.

Never paste the token, Internet Archive keys, proxy URL or cookie contents into CI, a ticket or a
release note. No v0.1 tag is created until these checks are reported complete.

## Webhook reverse proxy

Long polling is the default and needs no public address. For webhook mode, configure `public_url`
and the loopback `webhook_listen`, then proxy exactly that public path to the configured loopback
port. Preserve the `X-Telegram-Bot-Api-Secret-Token` header; the Go Telegram adapter rejects a
different token.

## Remove

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sudo sh -s -- --uninstall
```

On macOS leave out `sudo`. In a checkout, `sudo sh deploy/install.sh --uninstall --service` does the same.

Windows:

```powershell
powershell -ExecutionPolicy Bypass -File deploy\install.ps1 -Uninstall -Service
```

The service is removed, but configuration, jobs, credentials and archived data are left in place.
