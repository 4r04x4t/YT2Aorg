# Configuration

YT2Aorg reads an optional YAML file, which you create yourself; the web interface shows the command under
**Settings**. Every key is optional; unknown keys are rejected so typos are
caught. The server reads the file when it starts, so restart it after a change. Secrets are **not**
stored here: the Internet Archive keys come from the environment or the `ia.ini` file, the token of the
Telegram bot from a file of its own or the environment, and saved logins are in the job database, encrypted
with `secret.key`.

## Where files live

| System | config.yaml | Data | Work (downloads in progress) |
|---|---|---|---|
| Linux, FreeBSD | `$XDG_CONFIG_HOME/yt2aorg` (`~/.config/yt2aorg`) | `$XDG_DATA_HOME/yt2aorg` (`~/.local/share/yt2aorg`) | `$XDG_CACHE_HOME/yt2aorg/work` |
| macOS | `~/Library/Application Support/yt2aorg` | same | `~/Library/Caches/yt2aorg/work` |
| Windows | `%APPDATA%\yt2aorg` | `%LOCALAPPDATA%\yt2aorg` | `%LOCALAPPDATA%\yt2aorg\work` |

`YT2AORG_HOME=/some/dir` puts everything under one directory (handy for jails and containers).
Tools installed by `yt2aorg setup` go to `<data>/bin`.

## config.yaml

This is every key. Write only those into your file that you want to change: the example names a proxy, a
cookies file and folders that you do not have.

```yaml
collection: opensource_movies    # Internet Archive collection when a command names none: your own,
                                 # opensource_movies or test_collection (for a try). Without it, several
                                 # videos need --collection. Audio sites (SoundCloud) stay audio items
                                 # in any collection
work_dir: /srv/yt2aorg/work      # folder for downloads in progress (default: see the table above)
reserve: 1GB                     # free space that must remain after a download and while a live
                                 # stream is recorded (default 1GB)
max_work: 9GiB                   # storage cap: most working space all downloads may use, and room
                                 # for live segments that wait for upload (default: none)
data_cap:
  limit: 100GB                   # downloaded + uploaded bytes per period (default: none)
  period: month                  # day or month (default month)
threads:
  downloads: 1                   # 1 = strictly sequential (default); >1 = parallel workers, each
                                 # still download, upload, delete; space and caps are never overbooked
  uploads: 1                     # uploads in parallel, 1-8 (default 1)
  fragments: 1                   # yt-dlp concurrent fragments per video, 1-32 (default 1)
  live: 1                        # live streams recorded in parallel by `serve`, 1-4 (default 1), in
                                 # addition to downloads; a second stream waits when all are busy
rate_limit:
  download: 5MB                  # bytes per second for each connection, 0 = unlimited (default)
  upload: 0                      # bytes per second for all uploads together, 0 = unlimited (default)
  sleep_requests: 1s             # pause between the requests to a site, also between two runs of
                                 # yt-dlp (default 1s)
  sleep_min: 5s                  # random pause between two videos of a site (default 5s-15s)
  sleep_max: 15s
  sites:                         # other pauses for the queued videos of single sites (default: none)
    twitch.tv: {sleep_min: 5s, sleep_max: 15s}
proxy: socks5://127.0.0.1:9050   # http, https, socks5 or socks5h; for requests to video sites
                                 # (default: none)
routes:                          # several ways to video sites, see "Routes" below (default: none)
  order: [proxy, office]         # the first one that works is used; names from below, proxy for the
                                 # setting above, and direct if downloads may go without a route
  named:
    office:                      # up to 32 small letters, digits and hyphens
      type: proxy
      address: socks5h://proxy.example:1080 # http, https, socks5 or socks5h, never with a password
      login_file: office.login   # user name and password on two lines, chmod 600; a relative path is
                                 # in the folder of config.yaml (default: no login)
    vienna:
      type: wireguard
      file: vienna.conf          # the file of your VPN provider for wg-quick, chmod 600
      dns: []                    # DNS servers in the VPN, instead of those in the file
    oslo:
      type: openvpn              # Linux only, and needs a right; WireGuard is easier
      file: oslo.ovpn            # the profile of your VPN provider, chmod 600
      login_file: oslo.login     # as for a proxy, when the VPN wants a login
      dns: []                    # as above
  check:                         # what `yt2aorg routes test` asks
    address: https://checkip.amazonaws.com/
    speed: https://speed.cloudflare.com/__down?bytes=5000000 # "" does not measure the speed
cookies: /path/to/cookies.txt    # Netscape cookies.txt of your own logged-in session (default: none);
                                 # a saved login is better, see docs/user/login-sessions.md
streams: mux                     # mux (join best video+audio losslessly, needs ffmpeg) or separate
comments: off                    # comments of each video: off (default), top or all
comments_limit: 0                # most comments per video, replies included, 0-50000; 0 = 500 for top,
                                 # 5000 for all
comments_max_size: 20MB          # most bytes they may add to an info.json, up to 200MB (default 20MB)
chat: off                        # chat of streams, recorded live or as a replay: off (default),
                                 # messages or messages+avatars
extras_timeout: 30m              # time limit for the comments, the chat replay and its pictures of one
                                 # video, each (default 30m)
twitch:
  live: past-broadcast           # running Twitch streams: past-broadcast (default) archives the video
                                 # that Twitch keeps, after the end; record records while they run
include_members_only: false      # decides nothing any more; see "Older keys" below
ramdisk: off                     # off, auto (Linux /dev/shm) or a RAM disk path for videos that fit
log:
  level: info                    # debug, info, warn or error
  format: text                   # text or json (logs go to stderr)
server:
  database: /srv/yt2aorg/jobs.sqlite # default: jobs.sqlite in the data directory
  lease: 2m                      # worker lease length
  heartbeat: 30s                 # lease renewal interval; shorter than lease
  poll: 1s                       # pause while no job is runnable
  backoff_base: 30s              # first retry delay before jitter
  backoff_max: 30m               # maximum exponential retry delay
  max_attempts: 5                # terminal failure after this many runs
  retention: 720h                # forget ended jobs after 30 days; 0 keeps them (see below)
telegram:
  token_file: /srv/yt2aorg/telegram-token # default: telegram-token beside config.yaml
  public_url: ""                 # empty: long polling; https URL: webhook mode
  webhook_listen: 127.0.0.1:8090 # local listener behind the HTTPS reverse proxy
  max_pending_previews: 5        # active previews per user; a message with more links becomes one
                                 # list preview
  max_queued_jobs: 100           # unfinished jobs per user, also for /retry; any positive number
  max_entries_per_link: 50       # videos accepted from one playlist or channel link
  max_concurrent_resolves: 2     # yt-dlp lookups at once, for link previews and /channels add
  resolve_timeout: 30s           # time limit for looking up one link; a channel, a playlist and
                                 # /channels add may take 10 times as long, a .txt list 20 times
  preview_ttl: 15m               # callback state expiry
  allow_generic_urls: false      # public generic sites for non-admin users; admins always may
  users:
    - id: 123456789
      role: admin                # admin or user; at least one admin
      language: en               # optional: en or hu
web:
  enabled: true                  # false switches the web interface off
  listen: 127.0.0.1:8091         # any other address needs HTTPS, see below
  public_url: ""                 # https address of the reverse proxy or own certificate, without a path
  tls_cert: ""                   # PEM files of an own certificate; both or none
  tls_key: ""
  trusted_proxies: []            # addresses or private networks of a reverse proxy on another machine
  login_ttl: 10m                 # how long a login link works (1m-1h)
  session_ttl: 720h              # how long a login lasts (1h-2160h)
```

**Older keys.** `include_members_only` is still read, so that an older file loads, but it decides nothing. What
happens with members-only, premium and private videos is chosen for each channel, see
[Videos that need a login](user/login-sessions.md#members-only-premium-and-private-videos).

**Names with a dot.** The guides and the settings page write a setting inside a section as
`data_cap.limit`. In the file this means two lines, the second one indented with two spaces, as above. The
short form `data_cap.limit: 100GB` works, too.

**Paths** may begin with `~/`, the home folder of the user that runs YT2Aorg. For a service this is
`/var/lib/yt2aorg`. The systemd service may write only there; how to give it a `work_dir` on another disk is in
the [server guide](deploy/server.md#downloads-on-another-disk). `cookies` names a file in Netscape format; how to
make one is in [Videos that need a login](user/login-sessions.md#1-export-the-login).

`web.listen` takes an IP address or `localhost`. An address that other computers can reach is refused
unless nobody can use it without HTTPS:

| `web.listen` | Also needed |
|---|---|
| `127.0.0.0/8`, `::1`, `localhost` | nothing; `public_url` for a reverse proxy on the same machine |
| any other, own certificate | `tls_cert`, `tls_key` and `public_url` |
| any other, reverse proxy on another machine | `trusted_proxies` and `public_url`; the proxy must send `X-Forwarded-Proto: https` |

`trusted_proxies` accepts single addresses and private networks, but no public networks. The certificate
files are read again when they change.

An older version of YT2Aorg refuses a file with keys that it does not know, such as `web` or `twitch`. See
[Going back](deploy/upgrade.md#going-back).

These `telegram` settings also apply to the web interface, together with the bot:
`max_pending_previews`, `max_queued_jobs`, `max_entries_per_link`, `max_concurrent_resolves`,
`resolve_timeout`, `preview_ttl` and `allow_generic_urls`.

## Reasons in the log

A line about a job that waits or stops has the fields `error_kind`, `reason`, `help` and `goes_on`: the name of the
reason, the cause, what you can do, and when it goes on by itself. [Why it stops, and when it goes
on](user/why-it-stops.md) lists all of them. No keys, cookies or addresses of videos are in these lines.

## Workers and speed

`yt2aorg serve` runs `threads.downloads` workers for videos and `threads.live` more workers for live
streams. A stream can run for days, so it never waits behind videos and never holds them up. Raise
`threads.live` when watched channels stream at the same time; every stream needs its own bandwidth
and disk space.

Server workers share the inter-video pause per site within one server process, even when downloads
run in parallel. Different sites can proceed independently. This is not a distributed rate limit
across separate server processes. The looks of watched channels at new videos keep the same pause.
Videos that are already on archive.org need no request to their site, so there is no pause for them.
When a site asks for a bot check, longer pauses such as `sleep_min: 3m` and `sleep_max: 6m` help.

`rate_limit.sites` gives single sites a pause of their own, for example a short one for Twitch while
YouTube needs a long one. The key is the domain without `www.`; it also covers the other addresses of
the site, such as `clips.twitch.tv`. Both values belong together: with only `sleep_min` the file is
refused. The setting applies to the queue of the server. `yt2aorg archive` always uses the general
pause.

`twitch.live` is explained in [Twitch](user/twitch.md#streams-that-are-running). A stream of which
Twitch keeps no public video is recorded with both values.

`rate_limit.download` applies to each connection. With `threads.fragments: 4` and
`threads.downloads: 2`, up to eight connections run at once, so the total can reach eight times the
value. `threads.fragments` applies to ordinary downloads only. Live recordings always fetch one
fragment at a time, because yt-dlp would otherwise hold back everything until the stream has ended.

`streams: mux` needs ffmpeg to join video and audio. Without it `yt2aorg check` fails and the queue of the
server [waits](deploy/server.md#what-the-server-needs); with `streams: separate` only live recordings need
ffmpeg.

## Comments and chat replays

Comments and chat replays are fetched after the video itself and never fail or lose it, see
[Comments and chat replays](user/comments-and-chat.md). `comments: top` takes the most relevant
comments with at most 10 replies each, `all` the newest first. Live recordings get the chat, but no
comments.

`comments`, `comments_limit`, `comments_max_size` and `chat` also apply to watched channels without
settings of their own and to jobs from the bot. Jobs that are already queued keep the settings they
were created with.

The files count towards `max_work`, `reserve` and `data_cap`, but only use room that no video needs;
with too little of it, fewer comments are archived and the job says so. A chat replay is cut at
500 MB, and at most 2,000 profile pictures (32 MB) are fetched for one video.

## Disk space and data cap

Sizes accept `B`, `kB`/`k`, `MB`, `GB`, `TB` (powers of 1000) and `KiB`, `MiB`, `GiB`, `TiB`
(powers of 1024), case-insensitive. Durations use Go syntax: `750ms`, `5s`, `2m`.

When a site does not tell how large a video is, the download may use all the free space less
`reserve`, within `max_work` and half of the remaining `data_cap` (each video is downloaded and
uploaded once). The limit counts video and audio together. Separate video and audio that are joined,
and streams that arrive in pieces (HLS), need the space twice, so such a video may be at most half as
large. Other videos wait while a video of unknown size runs. With `threads.downloads` above 1 it
first gets a share of 2 GB, so the other downloads continue, and it is tried again with all the space
only if it is larger. A download that outgrows its space is stopped and reported; when the data cap
was the limit, a queued job waits for the next period.

When not even `reserve` is free, no video fits. The queue then waits: no job uses up an attempt, no site is
asked, and the server looks at the disk every minute. `jobs list`, `/queue` and the log say what is wrong.
`yt2aorg archive` stops at the first video. A video that is only too large for this disk is blocked, and the
others go on.

`reserve` and `max_work` also apply to live recordings. The size of a stream is not known in advance,
so a recording claims room for two segments (from the stream's bitrate, otherwise 4 GB, but never
more than `max_work`) and waits while other downloads use it. While it runs, free space and the size
of the waiting segments are checked every ten seconds. When a limit is reached, the recording stops,
the recorded segments stay on disk, and the next attempt uploads them before it continues. Without
`max_work`, a long archive.org outage can fill the disk up to `reserve`.

While uploads are held after a [spam verdict](deploy/server.md#archiveorg-takes-an-upload-for-spam), streams are still
recorded and nothing makes room. Then the recordings of streams that are over count for `max_work` as well. When a limit
is reached, streams are not recorded until there is room, and nothing that waits is deleted. The server warns before
that.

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
the next attempt adds the missing files to that item.

When a queued video does not fit what is left of the cap, its job waits for the next period. After you
have raised or removed the cap, restart the server: the waiting jobs that fit now run at once, the
oldest first. `yt2aorg jobs retry <id>` lets one waiting job check the cap again.

A queued video whose download and upload together need more than the whole `data_cap.limit` is blocked
with a message instead of being deferred to every new period. Raise the limit, restart the server,
then run `yt2aorg jobs retry <id>`.

Estimates and unmeasured traffic still mean the cap is not a hard network limit. Live recording does
not yet enforce this data cap.

## Routes

A route is a way to the video sites: one of your proxies, a VPN (WireGuard or OpenVPN), or the direct connection. Set up routes when a site does
not serve the address of your server, for example because YouTube asks it for a bot check. With `routes.order`,
everything that goes to a video site takes the first route in the list that works: yt-dlp, ffmpeg, live recordings,
comments and chats, the channel feeds, chat images and the safety check of links to unknown sites.

```yaml
routes:
  order: [home, office]
  named:
    home: {type: proxy, address: "http://home.example:3128", login_file: home.login}
    office: {type: proxy, address: "socks5h://office.example:1080"}
```

- **Nothing goes another way.** When no route in the list works, downloads wait and say why; the server tries again
  every minute, and uploads go on. Downloads connect directly only if you write `direct` into the list.
- **Uploads never use a route**, and neither do questions to archive.org, Telegram, the web interface and updates of
  the tools. There is no setting for it.
- **The proxy looks up the names of the sites**, your server does not, so `socks5` means the same as `socks5h` here.
- **After a bot check only that route rests** for that site, for as long as the site would be paused without routes. The
  next video takes the next route. The site is paused when every route rests. Routes do not allow more requests: the
  pauses under `rate_limit` count for a site over all routes together.
- **A video stays on its route.** If that breaks in the middle, the attempt fails and the next one chooses again. A
  recording may change at the end of a part.
- Formats that no proxy can carry (`rtmp`, `rtsp`, `mms` and websockets) are left out on a route. If a site offers nothing
  else, the job says so.
- The setting `proxy` can be one of the routes, under the name `proxy`. With `routes.order` it has to be in the list.
- `--proxy` replaces all routes for one command, and `--route NAME` uses only one of them (`archive`, `jobs run`, `jobs add`).

### WireGuard

```yaml
routes:
  order: [vienna]
  named:
    vienna: {type: wireguard, file: vienna.conf}
```

1. Download a configuration for WireGuard from your VPN provider, the kind that is made for `wg-quick`.
2. Put it next to `config.yaml` and run `chmod 600 vienna.conf`: it holds a key.
3. Name it as above, run `yt2aorg routes test vienna`, and restart the server.

- **The network of your computer stays as it is.** The VPN runs inside YT2Aorg, without root and without a network device.
  Your SSH session, uploads and every other program go on as before.
- **No command in the file runs.** `PreUp`, `PostUp`, `PreDown`, `PostDown`, `Table`, `FwMark`, `SaveConfig` and `ListenPort` have no
  effect; `yt2aorg routes` and the log name the ones that it found. Any other unknown setting is an error with its line.
- The names of the sites are looked up by the DNS servers in the file, through the VPN, and never by your computer. If the file
  names none, write the one of your provider into `dns`. Only the name of the VPN server itself is looked up by your computer.
- `AllowedIPs` has to include the Internet, usually `0.0.0.0/0, ::/0`.
- When the server does not answer, WireGuard does not say why: it can be gone, a key can be wrong, or your subscription has
  ended. After 25 seconds of silence YT2Aorg breaks off the downloads and tries again after 5 seconds, then less and less
  often, up to every 5 minutes.
- A key works in one place at a time. Commands beside the server use its tunnel. Do not use the same file on another computer or in
  another program at the same time; get a second one from your provider.

### OpenVPN

If your provider offers both, take WireGuard: it needs no rights and no other program. OpenVPN routes work on Linux only.

```yaml
routes:
  order: [oslo]
  named:
    oslo: {type: openvpn, file: oslo.ovpn, login_file: oslo.login}
```

1. Install OpenVPN 2.5 or newer, for example with `sudo apt install openvpn`. Do not start its own service for this file.
2. Put the `.ovpn` file of your provider next to `config.yaml` and run `chmod 600 oslo.ovpn`. Files that it names must be in the same folder
   or below, and those with a key need `chmod 600`, too.
3. If the VPN wants a user name and a password, write them on two lines into `oslo.login` and run `chmod 600 oslo.login`.
4. Give the service the right to make a network device. With systemd:

   ```bash
   sudo mkdir -p /etc/systemd/system/yt2aorg.service.d
   sudo tee /etc/systemd/system/yt2aorg.service.d/openvpn.conf <<'END'
   [Service]
   CapabilityBoundingSet=CAP_NET_ADMIN
   AmbientCapabilities=CAP_NET_ADMIN
   RestrictAddressFamilies=AF_NETLINK
   BindPaths=/dev/net/tun
   DeviceAllow=/dev/net/tun rw
   END
   sudo systemctl daemon-reload
   sudo systemctl restart yt2aorg
   ```

5. Run `yt2aorg routes test oslo` as the user of the service, while the server runs: the command uses the server's tunnel. Without the
   server it would need the right itself.

- **The network of your computer stays as it is.** YT2Aorg lets openvpn set no address, route or DNS, whatever the VPN server sends. There is a
  network device `yt2aorg-…` while the VPN is open; only downloads use it. Your SSH session and uploads go on as before.
- **Only `openvpn` gets the right**, not yt-dlp, ffmpeg or Deno. If the drop-in is missing or not whole, `yt2aorg routes` says what is.
- **Nothing in the profile runs.** A file with `up`, `down`, `plugin`, `script-security` or another setting that runs or loads something is refused with the
  line, and so is every setting that YT2Aorg does not know. Delete `up`, `down` and `script-security` if your provider writes them: they
  only change the DNS of the computer, which nobody wants here. Settings such as `redirect-gateway` have no effect and are named.
- The names of the sites are looked up in the VPN, by the DNS servers in `dns`, in the profile, or that the VPN server names, in this order.
- A refused password is tried again after an hour, so that your account is not locked. Restart the server after you have corrected it.
- These cannot be used: codes that are valid only once, keys with a password, VPNs that give out public addresses, and IPv6 in the tunnel.
- Other computers in the VPN can reach services of your server that listen on all addresses, such as SSH. With most providers these are
  not other customers, but the provider itself. WireGuard does not have this weakness.

`yt2aorg routes` shows the routes, what is wrong with them and where they rest. `yt2aorg routes test` finds out whether
they work, how fast they are and which address sites see; it asks the two services under `check` and downloads at most
5 MB. No video site is asked, unless you add `--site LINK`. `yt2aorg routes off NAME` and `on NAME` switch a route without
a restart. The web interface has the same under **Settings**, and the bot under `/routes`.

A site that is paused already stays so when you switch on another route: end the pause on the overview of the web interface.
A restart after a change of `config.yaml` ends the pauses and rests that are older than the change.

A new password in a `login_file`, or a new `file`, counts after a restart. Whether YouTube accepts the address of a proxy or VPN cannot be known
before you try it: addresses of data centres often get the same bot check.

Two weaknesses remain with the setting `proxy` alone and are gone when the same proxy is a route: ffmpeg, which downloads
some streams, ignores every proxy that is not `http://` and connects directly, and so do the formats named above. One
remains with routes too: ffmpeg before version 9 does not check the certificates of the sites that it downloads from.

On Google Colab, YT2Aorg refuses `proxy`, `--proxy` and every route, because
[Google's rules](https://research.google.com/colaboratory/faq.html) forbid connecting to remote proxies there.

## Proxy, cookies and keys

If the file contains a proxy password and other users can read it, YT2Aorg warns you to run
`chmod 600` on it. Passwords are shown as `****` in every message.

`proxy` is used for everything that goes to a video site: yt-dlp, the channel feeds of YouTube and
the profile images of a live chat. Uploads to archive.org, the Telegram bot and the safety check of
links to unknown sites do not use it. With several proxies, use [routes](#routes).

The configured `proxy` and `cookies` paths are machine-local runtime settings. They are deliberately
omitted from SQLite job options and are injected into each archive run from the active server
configuration. The `--proxy` and `--cookies` flags of `yt2aorg jobs add` are used only to look up the
links. The server downloads with its own `proxy` and `cookies` settings.

yt-dlp never works on your cookies file itself. Each call, and each process of a live recording, gets
a private copy (mode `0600`) in the work directory, which is deleted when the call ends, so the file
may be read-only and you can replace it at any time. After a crash or a power loss such a copy, or a
file with the proxy address, can stay in the work directory; the first yt-dlp call that runs an hour
or more later removes it. Cookies that a site renews during a call are not saved; export the file
again when the session expires. A relative `cookies` path is resolved against the directory in which
YT2Aorg is started, so use an absolute path for a service.

A download without the configured cookies file fails instead of running without your session. When the file is
missing, `yt2aorg check` reports it and the queue of the server
[waits](deploy/server.md#what-the-server-needs). The same happens when the file disappears while the server
runs: the job that noticed it waits without using up an attempt, no other video is started, and the server
looks for the file again every minute.

A cookies file is sent with almost every request and is not encrypted. A login that you save with
`yt2aorg sessions add` is encrypted and used only where it is needed, so it is the better choice, see
[Videos that need a login](user/login-sessions.md).

Live streams in HLS format are refused when their media server needs a cookie from this file: yt-dlp
would pass it to ffmpeg as an argument, where other users of the computer could read it. Record such
a stream without `cookies`, if the site allows that. Finished videos in this format are downloaded by
yt-dlp itself; the few that need ffmpeg are stopped for the same reason.

Many sites do not say whether a video is for everybody. With a cookies file, YT2Aorg then asks once more
without it, and does not publish what others cannot see, see
[Videos that need a login](user/login-sessions.md).

If archive.org rejects the Internet Archive keys, the queue pauses in the same way: nothing is downloaded, the
server writes one error to its log and tries again every 15 minutes, and the bot tells the user of the job that
noticed it what has to be done. If archive.org accepts the keys when it is asked but refuses the uploads, a few
videos are downloaded before the server stops trying. Enter correct keys in the web interface, or run
`yt2aorg setup`; the waiting jobs then continue by themselves. Only with `web.enabled: false` does the server need
a restart to use new keys. Live streams are still recorded during such a pause. `yt2aorg check` asks archive.org whether it accepts the keys. When archive.org
does not answer, the check says so and does not count it as a problem of the keys.

If archive.org takes no new items of your account in one collection, only the videos for this collection wait. The first
one is blocked, and the others are not downloaded. One of them tries again every 6 hours. To move them all to another
collection, run `yt2aorg jobs change-collection <old> <new>`. If archive.org has given you access, retry the blocked job; the others
follow by themselves.

yt-dlp, Deno and ffmpeg receive an allowlisted child environment containing only runtime paths,
locale, temporary-directory and certificate settings. Bot tokens and Internet Archive keys are never
inherited by tool processes.

`server.retention` applies to jobs that are done, skipped, failed or cancelled. A blocked job waits for your
decision and stays until you retry or cancel it, and so does a job that waits for a login. A job of a live stream stays as long as it has recorded
footage on the disk that is not uploaded, because nothing else knows whose footage that is.

Relative `server.database` paths stay inside the data directory. The parent and database are
created with owner-only permissions.

## Telegram

Telegram abuse limits are per local server process and apply independently to every allowlisted
user. Expired previews release their capacity, and resolver calls beyond the concurrency limit wait
inside the configured timeout instead of starting extra yt-dlp processes.

A `.txt` list holds at most 50 links and counts as one pending preview. Its links are looked up one
after another. When the videos do not fit `max_queued_jobs`, the bot queues as many as fit and says
how many it left out. Blocked jobs count as unfinished.

Known video sites continue to resolve normally, for links as well as for `/channels add`. Other sites
are administrator-only unless `allow_generic_urls` is enabled. For them the host, every redirect and
the address that is dialled are checked before yt-dlp runs; loopback, private, link-local, unspecified
and reserved targets are refused, also when an IPv6 address only translates to one. This check does
not control yt-dlp itself: a hostile site can still answer yt-dlp with a redirect to an internal
address. Treat `allow_generic_urls` as trust in your users, and restrict the server's outgoing
connections if internal services must stay out of reach.

Users who are not administrators can have a watched channel checked every five minutes at most.
Watched channels have no other keys in this file; see [Watched channels](user/channels.md).

For `telegram.token_file`, an environment token in `YT2AORG_TELEGRAM_TOKEN` takes precedence.
Otherwise the file and its directory must be private (`0600` file, `0700` directory on Unix).

The server starts without Telegram: it logs an outage and tries again, at most every five minutes or
as long as Telegram asks for. When Telegram rejects the token, the server logs that once and runs on
without the bot; store a valid token and restart it.

Unlisted Telegram users receive no reply. With `public_url`, YT2Aorg derives a webhook secret from
the bot token and verifies Telegram's `X-Telegram-Bot-Api-Secret-Token` header. Telegram accepts only
the ports 443, 80, 88 and 8443 in `public_url`. When it refuses the address, the log says
`telegram refused the webhook` and quotes the reason in `answer`. The server keeps running, but the
bot receives no messages until `public_url` is corrected and the server restarted.

## What overrides the file

`--proxy` and `--route` replace [the routes](#routes) for one command. Options of the command line, such as `--collection`, `--streams` or `--comments`, override the file for one
command, and the options of a [watched channel](user/channels.md) for that channel.
`rate_limit.sites` sets pauses for single sites.
