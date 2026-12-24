# Configuration

YT2Aorg reads an optional YAML file. Every key is optional; unknown keys are rejected so typos are
caught. Secrets (Internet Archive keys, bot tokens) are **not** stored here: they come from the
environment or the `internetarchive` `ia.ini` file.

## Where files live

| System | config.yaml | Data | Work (downloads in progress) |
|---|---|---|---|
| Linux, FreeBSD | `$XDG_CONFIG_HOME/yt2aorg` (`~/.config/yt2aorg`) | `$XDG_DATA_HOME/yt2aorg` (`~/.local/share/yt2aorg`) | `$XDG_CACHE_HOME/yt2aorg/work` |
| macOS | `~/Library/Application Support/yt2aorg` | same | `~/Library/Caches/yt2aorg/work` |
| Windows | `%APPDATA%\yt2aorg` | `%LOCALAPPDATA%\yt2aorg` | `%LOCALAPPDATA%\yt2aorg\work` |

`YT2AORG_HOME=/some/dir` puts everything under one directory (handy for jails and containers).
Tools installed by `yt2aorg setup` go to `<data>/bin`.

## config.yaml

```yaml
collection: my_collection        # default Internet Archive collection
work_dir: /srv/yt2aorg/work      # override the work directory
reserve: 1GB                     # free space that must remain after a download (default 1GB)
max_work: 9GiB                   # storage cap: largest download allowed (default: none)
data_cap:
  limit: 100GB                   # downloaded + uploaded bytes per period (default: none)
  period: month                  # day or month (default month)
threads:
  downloads: 1                   # 1 = strictly sequential (default); >1 = parallel workers, each
                                 # still download, upload, delete; space and caps are never overbooked
  uploads: 1                     # uploads in parallel, 1-8 (default 1)
  fragments: 1                   # yt-dlp concurrent fragments per video, 1-32 (default 1)
rate_limit:
  download: 5MB                  # bytes per second, 0 = unlimited (default)
  upload: 0
  sleep_requests: 1s             # pause between metadata requests (default 1s)
  sleep_min: 5s                  # random pause between two videos (default 5s-15s)
  sleep_max: 15s
proxy: socks5://127.0.0.1:9050   # http, https, socks5 or socks5h
cookies: /path/to/cookies.txt    # Netscape cookies.txt of your own logged-in session
streams: mux                     # mux (join best video+audio losslessly) or separate
include_members_only: false      # direct CLI only; queued jobs never publish members-only content
ramdisk: off                     # off, auto (Linux /dev/shm) or a RAM disk path for videos that fit
log:
  level: info                    # debug, info, warn or error
  format: text                   # text or json (logs go to stderr)
server:
  database: /srv/yt2aorg/jobs.sqlite # empty selects <data>/jobs.sqlite
  lease: 2m                      # worker lease length
  heartbeat: 30s                 # lease renewal interval; shorter than lease
  poll: 1s                       # pause while no job is runnable
  backoff_base: 30s              # first retry delay before jitter
  backoff_max: 30m               # maximum exponential retry delay
  max_attempts: 5                # terminal failure after this many runs
  retention: 720h                # prune terminal jobs older than 30 days; 0 keeps history
telegram:
  token_file: /srv/yt2aorg/telegram-token # default: <config>/telegram-token
  public_url: ""                 # empty: long polling; https URL: webhook mode
  webhook_listen: 127.0.0.1:8090 # local listener behind the HTTPS reverse proxy
  max_pending_previews: 5        # active previews per user
  max_queued_jobs: 100           # active jobs submitted by each user
  max_entries_per_link: 50       # videos accepted from one playlist or channel link
  max_concurrent_resolves: 2     # bounded yt-dlp preview lookups
  resolve_timeout: 30s           # timeout for one preview lookup
  preview_ttl: 15m               # callback state expiry
  allow_generic_urls: false      # public generic sites for non-admin users; admins always may
  users:
    - id: 123456789
      role: admin                # admin or user; at least one admin
      language: en               # optional: en or hu
```

Server workers share the inter-video pause per site within one server process, even when downloads
run in parallel. Different sites can proceed independently. This is not a distributed rate limit
across separate server processes.

Sizes accept `B`, `kB`/`k`, `MB`, `GB`, `TB` (powers of 1000) and `KiB`, `MiB`, `GiB`, `TiB`
(powers of 1024), case-insensitive. Durations use Go syntax: `750ms`, `5s`, `2m`.

The data-cap usage file persists across restarts. Missing fields, invalid or future periods, and
negative byte counts are reported as errors rather than treated as available budget. Correct clock
problems and reconcile the usage file rather than deleting it to clear an error. Transfer estimates
too large to represent safely are rejected rather than bypassing space or data-cap checks. This
includes overflow while summing selected formats or estimating from bitrate.

Changing `data_cap.period` between daily and monthly within a month requires reconciling the usage
file for the new period first; the previous period's total alone cannot establish the new total.
After a calendar-month boundary, an older period can roll over normally.

Usage-file writes are serialized between current-version processes using an adjacent `.lock` file
on supported systems (Linux, macOS, Windows and the supported BSDs). Keep this file in place while
processes are running, and use a filesystem with reliable advisory locking. Upload charges are
checked and recorded atomically, but separate processes still do not coordinate initial download
reservations.

If measuring or recording usage fails, the current ordinary-video transfer fails and the shared
archiver refuses further ordinary-video downloads and uploads for the rest of that process;
downloads already in progress may continue.
Repair the usage file and reconcile any unrecorded traffic before restarting. This protection is
not durable across restarts or shared across processes. Uploads are charged in full before they
start, even if an upload subsequently fails or is cancelled. Each retried ordinary-video upload
request is also charged in full before it is sent; a retry is stopped if it does not fit.
If a download leaves insufficient budget for its upload, the upload is deferred and the downloaded
files are removed; retrying downloads them again. If a retry was stopped after an item was created,
the next queued attempt can require manual ownership inspection rather than automatically resuming.
Estimates and unmeasured traffic still mean the cap is not a hard network limit. Live recording does
not yet enforce this data cap.

If the file contains a proxy password and other users can read it, YT2Aorg warns you to run
`chmod 600` on it. Passwords are shown as `****` in every message.

The configured `proxy` and `cookies` paths are machine-local runtime settings. They are deliberately
omitted from SQLite job options and are injected into each archive run from the active server
configuration.

yt-dlp, Deno and ffmpeg receive an allowlisted child environment containing only runtime paths,
locale, temporary-directory and certificate settings. Bot tokens and Internet Archive keys are never
inherited by tool processes.

Relative `server.database` paths stay inside the data directory. The parent and database are
created with owner-only permissions.

Telegram abuse limits are per local server process and apply independently to every allowlisted
user. Expired previews release their capacity, and resolver calls beyond the concurrency limit wait
inside the configured timeout instead of starting extra yt-dlp processes.

Known video sites continue to resolve normally. Other sites are administrator-only unless
`allow_generic_urls` is enabled. Generic hosts, redirects and dial-time DNS results are checked and
loopback, private, link-local, unspecified and reserved targets are refused before yt-dlp runs.

For `telegram.token_file`, an environment token in `YT2AORG_TELEGRAM_TOKEN` takes precedence.
Otherwise the file and its directory must be private (`0600` file, `0700` directory on Unix).
Unlisted Telegram users receive no reply. With `public_url`, YT2Aorg derives a webhook secret from
the bot token and verifies Telegram's `X-Telegram-Bot-Api-Secret-Token` header.

> Command-line flags override the file. Per-site and per-channel overrides arrive with
> `yt2aorg serve`.
