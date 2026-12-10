# Self-hosted server

`yt2aorg serve` runs the durable SQLite queue and local worker pool. The bot and `yt2aorg jobs`
commands use that same queue.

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
refuses to run when yt-dlp or upload keys are missing, prints every readiness check, and reports
why Telegram is off when no token or allowlist is available.

The Unix service account has no login shell. Directories are owner-only and the unit limits
filesystem writes, privileges, namespaces, devices, realtime scheduling and executable memory.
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

Channels and playlists are expanded before enqueueing so every durable job represents one video.

The jobs command must use the same `config.yaml` and `YT2AORG_HOME` as the service. A stop request
is graceful: the dispatcher cancels the active process, releases its lease and leaves the persisted
job runnable after restart.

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
