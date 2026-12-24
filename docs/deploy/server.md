# Self-hosted server

`yt2aorg serve` runs the durable SQLite queue and local worker pool. The bot and `yt2aorg jobs`
commands use that same queue.

Videos and live streams have separate workers: `threads.downloads` for videos and `threads.live`
(default 1, at most 4) for streams. A stream therefore neither waits behind queued videos nor holds
them up. One live worker records one stream at a time; raise `threads.live` when streams overlap.

## Install a service

The release installer installs a native service after it verifies the release checksum.

Linux with systemd or OpenRC:

```bash
sudo sh install.sh --service
```

FreeBSD:

```bash
sudo sh install.sh --service
```

macOS installs a LaunchAgent for the current user and must not run through `sudo`:

```bash
sh install.sh --service
```

Windows requires an elevated PowerShell prompt:

```powershell
powershell -ExecutionPolicy Bypass -File install.ps1 -Service
```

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

At startup the command verifies yt-dlp, the Internet Archive credentials and the work directory. It
refuses to run when yt-dlp or upload keys are missing and prints every readiness check. When no
token or allowlist is available, its first lines say why Telegram is off and which commands add
work without it.

The Unix service account has no login shell. Directories are owner-only and the unit limits
filesystem writes, privileges, namespaces, devices and realtime scheduling.
The Windows service runs as LocalService with ACLs on only its service home.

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

## Control

| Platform | Status | Restart |
|---|---|---|
| systemd | `systemctl status yt2aorg` | `sudo systemctl restart yt2aorg` |
| OpenRC | `rc-service yt2aorg status` | `sudo rc-service yt2aorg restart` |
| FreeBSD | `service yt2aorg status` | `sudo service yt2aorg restart` |
| launchd | `launchctl print gui/$(id -u)/org.yt2aorg.server` | `launchctl kickstart -k gui/$(id -u)/org.yt2aorg.server` |
| Windows | `Get-Service YT2Aorg` | `Restart-Service YT2Aorg` |

Jobs remain usable while the service is running:

```bash
yt2aorg jobs list
yt2aorg jobs show <id>
yt2aorg jobs retry <id>
yt2aorg jobs cancel <id>
```

Telegram is optional. Jobs can be enqueued directly with the same link normalization as `archive`:

```bash
yt2aorg jobs add --collection my_collection <url>...
```

Channels and playlists are expanded before enqueueing so every durable job represents one video. A
channel section that does not exist, such as Shorts, counts as empty. A link to a running or
scheduled stream becomes a live job; a scheduled one starts at its start time. If the stream begins
earlier, add the link again: the waiting job then starts at once.

The command reports links that already have an unfinished job instead of queueing them twice, with
the job's ID and state. A blocked job never runs again by itself: fix the reason that is shown, then
use `yt2aorg jobs retry <id>`. A live job that has already recorded something stays a live job until
its recording is uploaded, also when the stream has ended in the meantime.

`--cookies` and `--proxy` of `jobs add` are used only to look up the links. They are not stored; the
server downloads with the `cookies` and `proxy` settings of its own `config.yaml`.

The jobs command must use the same `config.yaml` and `YT2AORG_HOME` as the service.

`jobs cancel` stops a running job: at once from the bot, and within about two seconds from the
command line. An upload that was interrupted this way can leave an incomplete item on archive.org.
When you add the same link again right away, the new job waits until the old run has ended.

## Interruptions, retries and waiting jobs

A stop request is graceful: the dispatcher cancels the active process, releases its lease and leaves
the persisted job runnable after restart. A stop never counts as a failed attempt, for live jobs
too. A result that was already complete is still saved. A video job that was stopped while it was
uploading can end blocked after the restart, because the server cannot prove that the partial item
is its own; inspect the item before you retry.

| Situation | What the server does |
|---|---|
| The database is busy or fails for a moment | Logs `job queue unavailable; retrying`, waits up to one minute between tries and keeps running. A running job goes on while its lease is valid |
| The machine slept longer than `server.lease` | The worker keeps its job unless another server process took it over |
| A run fails | Retries with a growing delay, at most `server.max_attempts` times. A run that made durable progress, such as an uploaded live segment, starts the count again |
| A scheduled stream has not started | Runs again at the scheduled time, then every 5 minutes. Blocks the job 24 hours after the scheduled time, or 24 hours after the first look when that came later, for example after a retry |
| A video job finds a stream that still runs or is still being processed by the site | Looks again every 30 minutes. Blocks the job after 48 hours; a network error, a bot check or a restart in between does not start the 48 hours again |
| The data cap of this period is used up | Runs again when the next period starts |
| The video needs more than the whole data cap | Blocks the job at once; raise `data_cap.limit`, restart the server, then retry the job |

These waits do not count as attempts. `yt2aorg jobs show <id>` shows the reason and the next run.

## M1 release verification (owner)

Do this on a disposable test collection and test video before marking M1 ready:

1. Install the service for the target platform, confirm `yt2aorg check` reports all required tools
   and keys ready, and confirm the service status is active/running.
2. Put the Internet Archive access/secret keys in the service home's `ia.ini` through
   `yt2aorg setup`; configure the bot token and one allowlisted private-user ID.
3. Enqueue one short owned video with `yt2aorg jobs add --collection <test_collection> <url>`, then
   enqueue another by sending its URL to the bot. Confirm both jobs end in `done` and no job is
   archived twice.
4. Confirm the bot's final reply contains the `https://archive.org/details/...` page and that the
   item has the expected media and `info.json`.
5. Repeat with one job stopped ungracefully during each visible state (`downloading`, `uploading`
   and `verifying`): wait for the state with `yt2aorg jobs show <id>`, send the platform service a
   SIGKILL/force-stop, restart it, and confirm the same job finishes without a duplicate item or a
   stuck lease.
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

Pass `--service` with uninstall:

```bash
sudo sh install.sh --uninstall --service
```

Windows:

```powershell
powershell -ExecutionPolicy Bypass -File install.ps1 -Uninstall -Service
```

The service is removed, but configuration, jobs, credentials and archived data are left in place.
