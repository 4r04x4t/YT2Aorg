# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

No version has been released yet. Do you run an older build of `main`? Then the first entries under *Changed* matter
to you, and [Upgrading a server](docs/deploy/upgrade.md) shows the way.

### Changed

- **Breaking:** the job database has a new format, version 15. The first start of the new program changes it, also when
  that is only `yt2aorg jobs list`, and saves a checked copy next to it, for example `jobs.sqlite.v4.bak`. An older program
  cannot open the new format. Never use both on the same data, and upgrade only while no upload runs. The copy always
  holds the jobs of the moment of the upgrade: one of an earlier try is kept beside it, with its time in the name.
- An upload that archive.org has refused is not sent again by anything but `yt2aorg jobs retry` or a retry button: not by
  adding the link again, a watched channel or `yt2aorg archive`. While its spam check has refused one, nothing at all is
  sent to archive.org, by the server or by a command, and no video job starts; `yt2aorg jobs retry` or `jobs cancel`
  with the job ID or the item identifier lifts that. An upload that is under way at that moment is stopped before its
  last bytes and repeated afterwards. Spam verdicts that are already stored as blocked jobs hold the uploads from the
  first start.
- Live streams are recorded also while a spam verdict holds the uploads, and new ones start. Their segments wait on the
  disk, over restarts too, and are uploaded in order, once, when you have decided. `reserve` and `max_work` still hold;
  nothing unsent is deleted.
- A file that archive.org has accepted is never sent again by itself. When it is still not listed after a day (a segment
  of a recording: after 12 hours), the job stops until you retry it.
- The same holds for a file that archive.org got whole while its answer was lost, because the server was killed or the
  connection broke at that moment: nothing sends it again by itself, neither in the same run nor after a restart. A file
  that was cut off in the middle is still sent again without help.
- `yt2aorg archive` remembers what it has sent, together with the queue. Run again before archive.org lists the upload, it
  says so and sends nothing, also with `--fill-incomplete`. A job for the same video waits, and a command does not send
  again what a job has sent, also when that job was cancelled. To send it anyway: `yt2aorg jobs retry` with the item
  identifier or the job ID that the message names.
- A retried job of an older version whose item holds the video and its `info.json`, but no description or no thumbnail, does
  not call the video archived any more. It stops, names the missing files and sends nothing by itself;
  `yt2aorg jobs retry --item-is-mine` adds them. The same command now also works for such a job whose
  item holds only the video; it was refused although the job named it.
- When archive.org does not answer the look-ups of a job (HTTP 503), the job waits without using up an attempt and says so.
  Before, a short outage could end it as failed. After a day of that it does fail, and needs `yt2aorg jobs retry`.
- When archive.org asks for fewer requests while a job only looks something up, the job waits for it without using
  up an attempt. A recording goes on.
- An upload waits for archive.org's answer to its headers before it sends the file, so that a refusal that comes
  early is not lost and the refused file is not sent again.
- A job that an older version gave up on after archive.org had answered an upload with "503 SlowDown" or a spam
  verdict counts as refused and waits for its owner. Nothing sends it again by itself.
- `yt2aorg jobs run` with links names those whose upload archive.org has refused, with the reason and what to do, and ends
  with exit code 3. Before, it counted them as videos to archive and then said that nothing waits.
- A retry of an upload that archive.org refused under an older version does not call the item archived while it holds
  the video without its `info.json`. The job says that it cannot prove the item its own, and how to claim it.
- **Breaking:** `include_members_only` and `--include-members-only` no longer decide anything. Videos for members are
  skipped until an administrator chooses otherwise with `yt2aorg channels set <channel ID> --members-only …`.
- **Breaking:** `yt2aorg channels add` for a channel that is already watched changes nothing. Scripts that used it to change
  settings must use `yt2aorg channels set`.
- **Breaking:** `yt2aorg serve` starts a web interface on `127.0.0.1:8091`. With it, the server also starts when the
  archive.org keys, yt-dlp, ffmpeg or the configured cookies file are missing: the queue waits until the setup is complete.
  With `web.enabled: false` it refuses to start without them.
- A job that has reached a login wall, an age limit or members-only content no longer ends as blocked. It waits for a login
  (`needs_session`) or is skipped with its reason. Jobs that an older version has blocked need `yt2aorg jobs retry`.
- The queue, the bot, watched channels and live recordings archive videos of every supported site, also when the site does
  not say who may see them, and unlisted videos. When such a video was reached with a login, the site is asked once more
  without it; what others cannot see is not published. A page that shows visitors only a trailer counts as members-only,
  also when it tells no length. If you chose to keep or publish members' videos and have a login marked `--member`, such a
  site is asked once more with it, so that a trailer is not archived in the place of the film.
- A YouTube video that is already on archive.org is skipped before YouTube is contacted: at once, without the pause between
  two videos, also while YouTube asks for a bot check, and also when the video no longer exists there.
- `yt2aorg jobs add`, the bot and the web interface create no jobs for videos that are already on archive.org. They say how
  many there are and link to the items. Watched channels look on archive.org first, so archived videos need no request to the
  site and no place in the daily limits.
- `yt2aorg archive --dry-run` of a channel or a long list looks only at the first new video and plans the others from the
  listing, with their total length and an estimated size. It names videos that do not fit on the disk. `--plan-details` looks
  at all of them, which takes as many requests to the site as archiving.
- Far fewer requests per video: its page is read once per run instead of up to four times, and comments are fetched without
  YouTube's player.
- `rate_limit.sleep_requests` also applies between two runs of yt-dlp for the same site, whether a job, a watched channel, the
  bot or the web interface asks, and `sleep_min`/`sleep_max` also to
  the looks of watched channels at new videos. Live recordings start without that pause.
- While a site is left alone after a bot check, `yt2aorg jobs add`, the bot and the web interface accept a video link without
  contacting the site, and refuse a channel or list with the time from which it can be read. A stream added at that moment is
  archived when it has ended. A link that meets the bot check itself begins such a pause and is queued as well.
- `yt2aorg jobs add` queues the good links of a list when others are refused. It names each refused link with the reason and ends
  with the exit code 3. `yt2aorg archive` skips lines that are no links in the same way. A channel or playlist without a
  collection is refused before the site is asked.
- After a bot check, `yt2aorg archive` reports the videos it did not start in one line and says how to go on.
- When several videos need a collection, every interface names the same choices: your own, `opensource_movies`, or
  `test_collection` for a try. `--dry-run` shows the plan without one.
- Files are uploaded in a new order: `info.json` first, video and audio last. With `streams: mux`, an interrupted
  `yt2aorg archive` leaves an item that `--fill-incomplete` can complete.
- A queued job and `yt2aorg archive` look at archive.org again right before the first upload. If somebody else, or your
  server, has archived the video in the meantime, nothing is sent. The server and commands on the same data take turns with a
  video, because archive.org needs a while to list a new item: `archive` skips a video that a job has and names the job.
- Every link of a run appears in the report. Links whose videos were already listed are skipped with the reason, and channel
  tabs that do not exist are named but not counted as videos.
- A refused collection, an item name that belongs to another video, and a queued video that is too large for the available
  space are reported as blocked, so queued jobs do not ask the site about the same video again and again. After a refused
  collection, the other videos for it wait and are not downloaded.
- `yt2aorg channels set --collection` also moves the jobs of the channel that wait or were refused.
- A download without the configured cookies file fails instead of running without your session.
- A job waits up to 72 hours instead of 48 for the end of a stream and its finished video.
- Blocked jobs, jobs that wait for a login, and jobs with recorded footage that is not uploaded yet are no longer deleted
  after `server.retention`.
- `yt2aorg jobs add` says which links already have a job, in which state it is and how to retry a blocked one, that
  `--cookies` and `--proxy` are used only to look up the links, and reports an error when it finds no video.
- When a job is blocked because an item exists already, every interface shows the item and the command for each decision.
- `yt2aorg jobs retry` and `jobs cancel` name the job's state when it does not allow the action. `jobs retry` also runs a job
  that waits for the data cap or because of a refused collection.
- `yt2aorg` shows times as the clock of the computer does, for example `2026-12-24 08:32 CET` instead of
  `2026-12-24T07:32:16Z`. `jobs list` shows a next run only for jobs that wait.
- `yt2aorg jobs show` of a finished job names the comments and the chat that were archived, not those that were asked for.
- `yt2aorg jobs retry --item-is-mine` also completes an item without a video that existed before the job began, for example
  after the computer with the first job is gone.
- The selected sections of a watched channel also apply to new uploads, and a link such as `/@name/streams` selects only that
  section. Playlists, podcasts and similar sections are checked once a day.
- New watched channels without `--chat` follow `chat` in `config.yaml`. Channels with `chat` turned on also get the chat
  replay of finished streams.
- Adding a YouTube channel without `--backfill` says that only new videos are archived and how to get the older ones as well.
- Telegram users who are not administrators can have a channel checked every five minutes at most.
- Telegram bot: messages about jobs begin with the title and the link of the video and say in plain language what stopped a
  job and what to do next. `/help` lists administrator commands only for administrators, `/retry` respects the job limit, and a
  line in a `.txt` list must be a link.
- Telegram bot: reading a channel or playlist may take ten times `telegram.resolve_timeout`, and the bot says so when it takes
  longer.
- Live recording pauses while uploads are behind, so only about three segments are on disk at once. Streams that cannot be
  paused go on until the disk limits are reached. Audio-only and video-only streams can be recorded.
- The chat page has the title of the video instead of its ID, shows emojis as characters, and gives messages from before the
  start of a stream a negative time such as `-0:01:30`. Emojis that a channel made itself keep their name.
- Tracking parameters that name the person who shared a link (`fbclid`, `igsh`, `igshid`, and `si` on SoundCloud) are removed
  from pasted links.
- `check`, `setup`, `serve` and all hints print complete commands, and say when a service is installed that has its own keys
  and queue.
- Hungarian output is complete: states, checks, reasons and sizes are translated, with one word for each state, which
  `jobs list --state` accepts as well. `--help`, the server log and the details that other programs report stay English.
- `install.sh` restarts a running server only when its program, service definition or keys have changed, and reports an error
  with the last log lines when a completely configured server stops right after its start.

### Added

- **A server from start to end.** The installer sets up a server also without a published release, from a folder that
  `make server-bundle` builds. A new server gets pauses of 3 to 6 minutes between two videos of a site, is asked for its
  keys and Telegram token in hidden fields, and is left alone by `needrestart`. `--take-over` continues with the jobs and
  channels of an old data folder or backup, and what archive.org refused there stays refused.
- **Updates that lose nothing.** Before the installer replaces a server it looks for uploads and recordings that run, and
  asks; without a terminal it stops, unless `--wait` or `--interrupt` is there. It saves a checked copy of the job list, the
  old program and the settings. `yt2aorg-server --rollback` goes back.
- **`yt2aorg-server --logs`** makes one file for developers. Keys, tokens, cookies, logins, links, names and chat IDs are
  left out, and the finished file is searched for the real ones of the server. When one is found, there is no file.
- **`yt2aorg-server --remove-everything`** deletes a server with all its data. It first shows what goes, what stays and what is
  not on archive.org, and needs a typed `DELETE`. It deletes nothing that the installer did not create.
- `yt2aorg server status`, `support`, `take-over`, `init`, `backup` and `restore` do this work, also for a server that was
  started by hand. See [Looking after a server](docs/deploy/server-care.md).
- `yt2aorg jobs list`, the web interface and the bot say in English and Hungarian that uploads are held after a spam
  verdict: which upload was refused, what archive.org answered, what waits on the disk, how much room is left and for
  how many hours, and how to decide. The bot tells the administrators when that begins and ends, and warns when the room
  gets less than 12 hours or 10 GB and when it is used up.
- Whenever something stops or pauses, every place says why, what you can do, and when it goes on by itself or that it
  does not: `archive`, `jobs run`, `jobs list`, `jobs show`, `serve` at its end, the output with `--json` (`cause`,
  `action`, `goes_on`), the log (`reason`, `help`, `goes_on`), the web interface, the Telegram bot, and the screen and
  `report.txt` of the Google Colab notebook. [Why it stops](docs/user/why-it-stops.md)
  ([magyarul](docs/user/why-it-stops.hu.md)) lists every reason.
- While archive.org's spam check holds the whole queue, the overview, every waiting job, `jobs list`, `/queue` and the log
  say so. Before, only the refused job did.
- An upload that waits because archive.org is too busy says so everywhere, with the time of the next try.
- The advice fits the place where it is read: a job that waits is not to be retried, `jobs run` promises nothing for the
  time after its end, `archive` does not speak of jobs that it does not have, and both name the time of the next try when
  it is known. `jobs show` says so when the full disk, the keys or the cookies file hold the whole queue.
- While the server tries again every minute after such a problem, the log explains it once.
- The web overview names the reasons for which jobs wait or have stopped.
- The Colab notebook says for how long the session runs, and at the next start that the last one was cut off.
Archiving:

- `yt2aorg archive <url>...` archives videos, playlists and channels from any site yt-dlp supports to the Internet Archive in
  tubeup's item format. Each video is downloaded at the best quality without conversion, uploaded right away, verified and
  deleted before the next one starts. Videos already on archive.org are skipped.
- Every YouTube link form is understood: a video link with `list=` archives only that video, a channel link (also a bare
  `@handle`) expands to the chosen sections (default Videos, Shorts and Live). A video listed twice is archived once.
- `--limit N` for `archive` and `jobs run` takes the next N videos that archive.org does not have yet, with a few searches
  instead of one question per video. `--json` for `archive`, `check`, `jobs run` and `jobs restore` prints one JSON object per
  line.
- Whole channels, playlists and lists are looked up on archive.org at once. `yt2aorg archive` says how many of the videos are
  archived already before it starts with the others.
- `yt2aorg archive` and `yt2aorg jobs add` say what they are doing during the quiet minutes. Lines of a longer run begin with
  the place of the video, such as `[41/93]`.
- Comments of a video are archived with it: `comments: off | top | all` in `config.yaml`, `--comments`, `--comments-limit` and
  `--comments-max-size` for `archive`, `jobs add`, `jobs run` and `channels`, and `comments=` in the bot's `/channels`. They are
  stored in `info.json` and as a readable page. Off by default.
- The chat replay of finished streams is archived with ordinary videos, as the raw file and as an offline page
  (`chat: off | messages | messages+avatars`, `--chat`). Off by default.
- Dry runs, previews and results say which comments and chat replay are archived and what is missing. A missing one is a
  warning and never loses the video.
- `yt2aorg check` reports whether the tools, the archive.org keys, the cookies file, the work directory and the disk are
  ready, whether a `config.yaml` exists, and how to repair each problem. It asks archive.org whether it accepts the keys.
- `yt2aorg setup` installs checksum-verified yt-dlp and Deno and stores the archive.org keys in `ia.ini` with owner-only
  permissions; `--non-interactive --save-keys` for scripts.
- Optional `config.yaml`: collection, work directory, free-space reserve, storage cap, daily or monthly data cap, parallel
  downloads and uploads, speed limits, pauses, proxy, cookies, stream mode and RAM disk. Names with a dot
  (`data_cap.limit: 100GB`) and paths that begin with `~/` work, too.
- `rate_limit.sites` sets a pause of its own for single sites.
- Messages in English and Hungarian, chosen with `--lang`, `YT2AORG_LANG` or the system locale, with clear explanations for
  every reason why a video or job stops.

Server and queue:

- `yt2aorg serve` runs a durable job queue in SQLite with workers for videos and for live streams (`threads.live`, default 1,
  at most 4). `yt2aorg jobs add|list|show|retry|cancel` control it.
- `yt2aorg jobs cancel` takes several jobs, or all that match `--state` and `--query` after a question with their number.
- `yt2aorg jobs change-collection <old> <new>` gives all waiting and refused jobs of a collection another one.
- `/queue` and `yt2aorg jobs list` begin with what runs and what comes next, show the totals and say how many jobs are left
  out and how many wait for a login. The bot's reply to a new link says how many videos come first.
- An upload that was interrupted by a crash, a restart, a lost connection or a verification timeout is finished by itself. The
  same item gets only the missing files.
- `yt2aorg jobs retry --item-is-mine <id>` lets one job complete an existing archive.org item that you recognise as your own,
  also for live recordings.
- When archive.org rejects the server's keys, the cookies file disappears or the disk is full, the video queue waits instead of
  failing one job after the other. Every interface says what to repair, and the jobs then continue by themselves.
- When a site asks for a bot check, everybody with waiting videos is told once that the queue is paused, until when, why and
  what helps, and again when it goes on. `/queue`, `yt2aorg jobs list`, `yt2aorg channels list`, the web interface and the log
  show the pause.
- `yt2aorg jobs run [link]...` archives what waits in the queue, one complete video after another, and then ends. An
  interrupted run goes on with the same command. `--dry-run` shows what it would do and needs no access keys.
- `yt2aorg jobs run --backup DIR` and `yt2aorg jobs restore DIR` keep a copy of the queue in another directory, such as a
  mounted cloud drive, and continue with it on another computer. The copy never holds logins, proxies, or your choices and
  confirmations for members-only videos.

Web interface:

- `yt2aorg serve` has a web interface in English and Hungarian: overview, adding links with a preview, queue, history, live
  progress, channels and settings. It needs no Telegram bot, works on phones, with a keyboard and a screen reader, in light and
  dark, and loads nothing from other websites. Its guide is in [English](docs/user/web-interface.md) and
  [Hungarian](docs/user/web-interface.hu.md); the section `web` of `config.yaml` configures it.
- `yt2aorg web login` and the bot command `/web` give a one-time login link. As root the command finds the installed service.
- The archive.org keys can be entered in the web interface. They are used at once and never shown again.
- Comments and the chat of streams can be chosen when videos or channels are added there. The page of a finished job says how
  many comments and chat messages its item holds, what is missing and why.
- The web interface shows a pause after a bot check, can end it early, and explains how to save a login. It shows the complete
  command when a job waits for a login.

Logins and videos that are not for everybody:

- Login sessions: save your own `cookies.txt` with `yt2aorg sessions add`, or by sending it to the bot with `/sessions add`. It
  is stored encrypted and used only for videos that need it. A login that replaces another one keeps its marks
  (`--age-verified`, `--member`, `--channel`).
- Jobs for age-restricted, login-only and members-only videos wait as `needs_session` and start by themselves when a fitting
  login is added, or when one that rests after a bot check or a refusal can be used again.
- A choice for each channel for members-only, premium and private videos: `skip` (default), `keep-private` or `publish`.
  Publishing needs a recorded confirmation by an administrator, which can be withdrawn with
  `yt2aorg channels choices withdraw`.
- A private folder for videos that are kept on the server, with `yt2aorg private list`, `publish` and `remove`. The files are
  checked before they are published.
- A bot check is answered once per job with a fitting login before the site pauses.

Channels and live streams:

- `yt2aorg channels add|list|pause|resume|remove|set` and `/channels` manage watched channels: section backfill, interval or
  cron schedule, quiet hours, publication delay and daily limits. The lists show how many videos wait, how many streams are open
  and how many videos are not open to you.
- Live streams are recorded from the beginning, as long as the site still has it, in segments of 45 minutes. Each one is
  uploaded to the same item, verified and then deleted. Tested with simulated streams only, so call it experimental.
- `yt2aorg jobs add` and the bot recognise running and scheduled streams. A scheduled stream starts by itself; watched channels
  plan its recording two minutes before the announced time and move it when the time changes.
- The item of a live recording also holds `info.json`, the description and the thumbnail, with the title and the length the
  stream has at its end. If the video is deleted or closed right after the stream, the last public state is archived.
- The live chat can be recorded as raw data, as an offline page and with profile pictures.

Twitch:

- Past broadcasts, highlights, uploads, clips and collections by command line, bot, web interface and watched channel. Past
  broadcasts are archived oldest first, because Twitch deletes them, and keep that place after a pause or a failed attempt. The
  previews say when Twitch deletes them, and warn about `test_collection`.
- Running streams: when Twitch keeps a public past broadcast, it is archived after the end, from the first second. When it does
  not, the stream is recorded from now on, and the item says what is missing. `twitch.live: record` records every stream while
  it runs.
- If Twitch shows the past broadcast only after the recording has begun, and it fits on the disk, a video job takes over before
  anything is uploaded.
- Direct recordings leave out the advertising that Twitch marks. The file `<number>.recording.json` lists the beginning, every
  gap, and whether the end was recorded.
- Chat replays of past broadcasts, highlights and uploads, with emote pictures with `messages+avatars`. The chat is fetched
  with a login only when the video itself is not public.
- Broadcasts for subscribers follow the choice for members-only videos. Streams for subscribers are never recorded.
- Watched Twitch channels with the sections broadcasts, highlights, uploads and clips. Failed jobs start again while Twitch
  still shows the video. The lists show failed checks, and the bot reports a channel that cannot be found any more.
- A finished download of a past broadcast survives a restart of the server and failed uploads, also when Twitch has deleted the
  original meanwhile. It is deleted when archive.org lists the video. The download of a job that failed or was blocked stays for
  30 days, and `yt2aorg jobs show` says where; a download whose job is not in the list of the server is never deleted.

Telegram bot:

- A bot with an allowlist, English and Hungarian messages, long polling or a verified webhook, previews, quality and collection
  buttons, job progress, and commands for the queue, history, channels, logins and users.
- A `.txt` list, or a message with many links, gets one preview, and a single tap archives all accepted videos.
- The preview of a channel, playlist or list says how many of its videos are already on archive.org. Only the others are queued
  and count towards `telegram.max_entries_per_link`. For the link of an archived video the bot sends the page of the item.
- A channel with more videos than the bot takes from one link gets the complete `/channels add` command that archives all of
  them.
- Blocked and failed jobs have a Retry button, and the message of a waiting job says why it waits and until when. `/check` says
  how to repair what is missing.

Installation:

- One-command installer `deploy/get.sh` for Linux, macOS and FreeBSD. It shows its plan and asks first, installs missing
  packages such as ffmpeg, installs the newest release or builds from source, and can set up the background service, update and
  uninstall.
- Install scripts `deploy/install.sh` (Linux, macOS, FreeBSD) and `deploy/install.ps1` (Windows) that verify the release
  checksum before installing. `install.sh --check` shows what an installed program or service still lacks.
- Hardened service profiles for systemd, OpenRC, FreeBSD `rc.d`, launchd and the Windows Service Control Manager.
- Release builds for Linux, macOS, Windows and FreeBSD on amd64 and arm64; `yt2aorg version` prints version, commit and date.
- Google Colab notebooks in English and Hungarian that work without a release. They archive smaller lists from the browser,
  show a plan with number, hours and size first, and go on after a lost session
  ([guide](docs/deploy/colab.md)).
- `make colab` makes a folder for Google Colab that needs no published version: a static program, its checksum, both notebooks and a
  short guide in English and Hungarian. The notebook takes the program from an uploaded file or from Google Drive and starts it
  only when it matches the checksum.
- The Colab notebook explains an upload that archive.org has refused, never sends it again by itself, and has a step to leave it
  out or to send it once archive.org allows it.
- The Colab notebook warns when an upload that was cut off goes on in another collection than the chosen one, for example in
  `test_collection`, where it is deleted. No step sends anything while another session uses the list in Google Drive. Step 1
  installs a changed or damaged program again, and step 3 goes on after Google Drive stopped answering.
- `yt2aorg jobs run --json` names the `collections` of an upload that goes on, and marks a refused upload that was cancelled with
  `left_out`.
- `yt2aorg jobs run` names the videos of its list that archive.org has refused, also with `--dry-run`. With `--json` the last line
  has the upload that holds the queue in `held`.
- A [guide for upgrading a server](docs/deploy/upgrade.md) from an older version, also [in Hungarian](docs/deploy/upgrade.hu.md).

Routes to video sites:

- `routes` in `config.yaml` names several proxies (`http`, `https`, `socks5`, `socks5h`) and VPNs with WireGuard or OpenVPN, and an order. Everything that goes to a
  video site takes the first one that works, for `serve`, live recordings, `archive`, `jobs run` and all look-ups. When none
  works, downloads wait with the reason; they connect directly only if `direct` is in the list. The proxy looks up the names.
  Uploads, archive.org, Telegram and updates never use a route. The setting `proxy` works as before.
- A WireGuard route reads the `wg-quick` file of your provider. The VPN runs inside the program: no root, no change to the routes, the
  DNS or the firewall of the computer, and no command of the file runs. Names are looked up in the VPN. When its server is
  silent for 25 seconds, the downloads break off and wait. Commands beside the server share its tunnel.
- An OpenVPN route (Linux) reads the profile of your provider and runs the installed `openvpn`. The routes, the DNS and the firewall of the
  computer stay as they are, whatever the VPN server sends. Profiles with scripts, plugins or unknown settings are refused with the
  line. The service needs one more right for it, which `deploy/systemd/yt2aorg-openvpn.conf` gives; without it, `yt2aorg routes`
  says what is missing. WireGuard needs none.
- After a bot check only that route rests for the site, and the videos go on through the next one after the ordinary pause.
- `yt2aorg routes` shows the routes, `routes test` tells whether they work, how fast they are and which address sites see, and
  `routes on` and `routes off` switch them. `--route` limits a command to one. The web interface has a page for them under
  *Settings*, the bot has `/routes`, and `yt2aorg check` looks at them.
- On Google Colab every proxy and route is refused, because Google's rules forbid them there.

### Fixed

- "Too many requests" (HTTP 429, HTTP 403 and similar answers) is no longer called a bot check. It is `rate_limited`, and
  the site is left alone in the same way.
- A program such as yt-dlp that disappears during a run is named (`tool_missing`), and is not "an unexpected problem".
- `yt2aorg archive --json` no longer ends with "Nothing waits any more" after a block has left videos, and `jobs run --json`
  has a last line also after a technical problem.
- The message of a running job in Telegram no longer stays at "Downloading" when the server is stopped, and a job that
  the spam check refused no longer offers its retry command.
Uploads and the queue:

- `yt2aorg jobs restore` no longer calls a copy of the queue damaged that a newer version has made. It says so (`copy_too_new`) and
  leaves the copy alone.
- A recording, or an upload of separate streams, that was cut off no longer counts as the archived video. `jobs add`, the bot and
  `archive` say that a part is missing, and the job that began it can be retried to add the rest.
- What the queue knows about uploads and recordings survives a power failure.
- Videos that a crash, `kill -9` or a power failure left in the work directory or on the RAM disk are deleted when `serve`,
  `archive` or `jobs run` starts the next time. Files that another running yt2aorg uses, and live recordings, are never touched.
  Directories left by an older version are only reported.
- While archive.org is still processing an upload, or does not answer after a complete one, a job waits up to 24 hours without
  using up its attempts.
- A queued job that has already uploaded its video ends as done even if the video has been removed from its site in the
  meantime. One that somebody else archived after a failed download is skipped instead of waiting for a decision.
- Cancelling a job stops its download or upload promptly, and the same video no longer runs twice at the same time.
- A server stop no longer counts as a failed attempt, and the interrupted video keeps its place in the queue. A run that made
  progress no longer uses up an attempt, also when it ends with a crash.
- The server keeps running when the job database is busy, and no job is lost or run twice after the computer slept longer than
  the job lease.
- `yt2aorg serve` no longer crashes when a job finishes while the Telegram bot is off, and reports a fatal error with a non-zero
  exit code.
- With several workers, the same archive.org item is never uploaded by two videos at the same time.
- Verification fails when a local or remote file is missing, unreadable, listed twice or of another size or checksum, instead of
  reporting success.

Downloads:

- A video with a missing HLS or DASH segment, a skipped stream or streams that were not joined is no longer uploaded as complete.
  The download fails and is tried again.
- Without ffmpeg, a video that needs joining fails at once with a clear message instead of being downloaded in full first.
- A subtitle or thumbnail that cannot be downloaded no longer stops the video from being archived.
- Videos whose size the site does not report can be archived when there is room, and the download stops when it outgrows the free
  space, `max_work` or the data cap, also for HLS and DASH.
- Two downloads never share a directory, and HLS downloads claim the disk space that they need instead of half of it.
- The data cap counts cancelled downloads and repeated uploads, refuses a usage file that is damaged or from the future, and is
  checked again before the upload. After you raise or remove it and restart the server, the waiting jobs that fit run at once. A
  video that needs more than the whole cap is blocked instead of being postponed in every period.
- Ctrl+C during `yt2aorg archive` says what is on archive.org already and how to finish it. At the questions of `yt2aorg setup`
  it works at once, also while the secret key is hidden.

Finding videos:

- Different videos with the same file name, or pages that differ only in a private part of their address such as a token, are no
  longer dropped silently or taken for the same video.
- An incomplete, contradictory or outdated answer of archive.org's search is no longer taken as "not archived" or as proof that a
  video is archived.
- Direct links whose file name is a common word can be archived again; the archive search no longer looks for that word.
- A channel without a Shorts, Live or other requested tab no longer makes the whole run fail.
- Videos that a site lists without an ID, such as podcast feeds and Niconico channels, are no longer dropped, and names that
  contain `.part.` or `.temp.` are no longer rejected as unfinished.
- Captcha and IP-block messages from YouTube are treated as a bot check. Page or channel names such as "premium" no longer cause a
  wrong diagnosis. A site that does not answer is reported as such.
- Custom metadata such as `--meta Title=...` always replaces the generated value, whatever the capitalisation, also for live
  recordings.
- SoundCloud tracks archived into your own collection are uploaded as audio instead of video.

Live recordings:

- Streams with separate video and audio, such as those on YouTube, are recorded with both.
- A restart, a network error, a short pause of the stream or an archive.org outage no longer ends a recording. The next attempt
  hands over what is on disk and continues near the point where it stopped. When the stream ends while the server is off, the rest
  is taken from the finished video.
- Rejected archive.org keys or a refused collection no longer end a running recording. The footage waits on disk and is uploaded
  after the repair.
- Fragments are no longer lost after an interruption on some file systems, or when the site refuses several of them in a row.
- Footage that was public when it was recorded is archived even if the video is deleted or restricted afterwards.
- A stream that is already recorded is not recorded again when a later step fails or the server is killed.
- Recordings respect the free-space reserve and the storage cap and work with `threads.fragments` above 1.
- The live chat no longer delays the video or gets lost, and its page needs little memory.
- The item says that a stream was recorded from its beginning only when that is proved.
- A job for a scheduled stream, or for a finished stream that the site is still processing, waits without using up attempts and is
  no longer skipped for good.

Channels:

- Videos over the daily limit are not lost, a backfill finishes, and one broken video does not hold back the others. Pausing,
  removing or changing a channel during a check takes effect.
- A stream of a watched channel is archived even when its recording failed, never started, or had already ended when it was found.
  The publication delay no longer postpones recordings.
- Quiet hours over midnight end in the correct morning instead of suppressing all checks of the day.
- Adding a channel by its handle no longer picks another channel from a playlist or a joint upload.
- Twitch: the second live stream of a channel no longer counts as archived, and every form of a link to the same video finds the
  same job.
- Twitch: a harmless warning about preview pictures no longer pauses the site. Links that are deleted, offline or for subscribers
  only say so.

Bot, tools and installers:

- A Telegram outage at startup, a rejected token or a refused webhook address no longer stops the server, and a message that
  cannot be sent never changes the outcome of a job.
- Expired buttons, links that already have a job, links that cannot be archived and deleted progress messages all get a clear
  answer. Long lists are split at Telegram's limit.
- Your cookies file is never changed and may be read-only; relative cookies paths work everywhere. `jobs add` and `channels add`
  work with a proxy before the work directory exists.
- The configured proxy is also used for YouTube channel feeds and chat profile images.
- White space around the archive.org keys in environment variables is ignored.
- On Windows, tools that were installed while the server runs are found without a restart.
- `install.sh` keeps the installed program when the new one does not start, stops when it is interrupted, and never starts the
  interactive setup without a terminal.
- The Google Colab notebook works without a published release.

### Security

- The metadata of a video is checked again right before the upload. One that became private or members-only since the first look is
  not published, also by `yt2aorg archive`.
- Videos that a site shows only to certain accounts are recognised also where the site does not say so. They are never published
  without a confirmation.
- Temporary media links, IP addresses in every notation, login tokens and passwords are removed from the uploaded `info.json` and
  the item's metadata. The parts of a link that identify the video are kept.
- A direct link whose signature, token or address would become the public item name is refused before archive.org is asked and
  before anything is downloaded.
- Adding files to an existing archive.org item never replaces a file of somebody else, and no job adds to an item that it did not
  create unless you say that it is yours.
- Stored logins are encrypted. The bot deletes messages in which it recognises a login, whatever their caption or file name is, and
  never repeats their content.
- Cookies are not handed to ffmpeg as arguments, where other users of the computer could read them. A download or live stream that
  needs that is refused or stopped.
- The metadata that yt-dlp loads for a video can hold cookies of the site. It lies in the directory of the video and is deleted
  with it, also after the program was killed.
- yt-dlp, Deno and ffmpeg get only the environment variables that they need, never tokens, archive.org keys or the secret key. A
  proxy password does not appear in the process list.
- The web interface can be reached from other computers only with HTTPS. Its login links work once, and only hashes of them are
  stored.
- Links to other sites that bot users send, and channels that users add, are checked for internal network addresses, also at every
  later look. A user can no longer take over a channel that somebody else watches.
- The Telegram bot answers only private chats of allowlisted users. Its webhook refuses unauthorized requests at once and limits
  the size and time of a request.
- Text of websites and users cannot inject control characters, links or commands into the terminal or the chat. The offline chat
  page blocks scripts and all network access.
- Unsafe video IDs, feed entries and redirects of a channel's feed are refused before they become file names or requests.
- The log shortens web addresses to their host and names no tokens, cookies paths or proxy passwords. The check of a watched
  source sends only the public part of an address to archive.org.
- The job database, the keys, the RAM disk directory and the state of the web interface are readable only by their owner.

[Unreleased]: https://github.com/4r04x4t/YT2Aorg/commits/main
