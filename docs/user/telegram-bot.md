# Telegram bot

The self-hosted server includes an optional Go Telegram bot. It uses the same archive pipeline and
SQLite queue as the command line.

Completion messages are sent only after the final job state is saved. Notifications are
best-effort: a crash or Telegram failure after saving can leave a job without a completion message;
use `/job` or `/history` to check its saved state. If you delete the progress message, the result
arrives as a new message.

## Configure

Add at least one administrator and one or more optional users to `config.yaml`:

```yaml
collection: my_collection
telegram:
  token_file: /var/lib/yt2aorg/telegram-token
  users:
    - id: 123456789
      role: admin
      language: en
    - id: 987654321
      role: user
      language: hu
```

Get the bot token from BotFather and store it in the configured file with mode `0600`; its directory
must be `0700` on Unix. Do not put the token in `config.yaml`, a command argument or a service unit.
Alternatively, put it in `YT2AORG_TELEGRAM_TOKEN` in a provider-managed service environment.

Unlisted user IDs receive no reply. An administrator can inspect all jobs and use `/users`; a user
can list and control only jobs created by that user. The bot accepts only private chats where the
chat belongs to the sender; group, supergroup, channel and edited-message updates are ignored.

Then start the server:

```bash
yt2aorg serve
```

The server does not depend on Telegram. When Telegram cannot be reached at startup, the server logs
`telegram is not available` and tries again, first after a second and later at most every five
minutes (or as long as Telegram asks for); archiving and the channel observer keep running. When
Telegram rejects the token, the server logs `telegram bot is off` once and runs on without the bot.
Store a valid token and restart the server to turn the bot on again.

By default the bot uses long polling. To use a webhook, configure an HTTPS public URL and the local
reverse-proxy address. Telegram accepts only the ports 443, 80, 88 and 8443 in the public URL:

```yaml
telegram:
  public_url: https://bot.example.org/telegram
  webhook_listen: 127.0.0.1:8090
  users:
    - id: 123456789
      role: admin
```

YT2Aorg derives a `secret_token` from the bot token, registers it with Telegram and verifies the
matching request header in constant time. Webhook bodies are bounded and decoded before they reach
the Telegram library; malformed, oversized or unauthenticated requests never reach update
handlers. A request must arrive completely within ten seconds. Terminate TLS in a reverse proxy in
front of the loopback listener.

When the log says `telegram refused the webhook`, Telegram can be reached but does not accept
`public_url`; `answer` in the same line holds Telegram's reason, for example a wrong port or a host
name that it cannot resolve. The rest of the server keeps running and the bot tries again, but it
receives no messages until Telegram accepts the address. After a change in `config.yaml`, restart
the server.

Each allowlisted user has bounded pending previews and unfinished jobs. The job limit also applies
to `/retry`. Link expansion, resolver concurrency and preview time are capped independently; expired
previews stop consuming capacity. Defaults and overrides are documented in `docs/config.md`.

Known video sites use the normal yt-dlp flow. Other web links are administrator-only by default and
are preflighted for public DNS and redirect targets; loopback, private, link-local and reserved
addresses are refused. Set `telegram.allow_generic_urls` only to permit those same checked public
generic links for ordinary users.

## Archive

Send a link. YT2Aorg looks it up and sends a preview with the title, site, duration, size estimate
and Internet Archive collection. The preview of a channel or playlist shows its address, the number of videos
and the title of the first one. Use:

- **Archive** to enqueue one durable job per video.
- **Quality** to choose a lossless mux or separate original streams. YT2Aorg never transcodes.
- **Collection** to enter the collection. Several videos need one: `test_collection` for a try,
  `opensource_movies` for videos that are meant to stay, or your own
  ([more](getting-started.md#choosing-a-collection)).
- **Cancel** to discard the preview.

When [comments or chat replays](comments-and-chat.md) are turned on in `config.yaml`, the preview names
what will be archived with the video, and the result what was. If something is missing, the message says so;
the video itself is archived.

The buttons work until the preview expires (`telegram.preview_ttl`, 15 minutes by default) or the
server restarts. After that a tap answers that the preview has expired; send the link again.

When a video is not open to everybody, the preview says what will happen: its job waits for a login, or the video is kept
on the server or skipped, see [Videos that need a login](login-sessions.md). Most sites do not say who can watch a video;
what can be watched without a login is archived. The preview of a list, playlist or channel counts such videos among those
it checked; of a playlist or channel link that is only the first one.

### Videos that are already archived

The bot asks archive.org first. When the video of a link is there already, it answers with the page of the item,
and there is nothing to confirm. That also works for removed videos and while a site refuses requests.

The preview of a channel, playlist or list says how many of its videos are archived. **Archive** queues only the
others, and only these count towards `telegram.max_entries_per_link`. When archive.org does not answer for every
video, or the bot stopped looking because there are too many, the preview says so; each job looks again before it
downloads anything.

When a failed or cancelled job of yours has uploaded only a part of the video, the bot shows that job with its
**Retry** button instead: it adds what is missing.

### Large channels

Reading a large channel takes minutes, because the site delivers it page by page. The bot says so after some
seconds, and the preview takes the place of that message. It reads for ten times `telegram.resolve_timeout` at
most, and only one channel or playlist at a time, so that other links are still answered.

A channel with more videos than `telegram.max_entries_per_link`, or one that cannot be read in that time, gets no
preview. The answer holds the command that archives all of it:

```text
/channels add <link> <collection> backfill=true
```

Without `backfill=true` a watched channel archives new videos only. Administrators can also run
`yt2aorg jobs add <link>` on the server, which has no such limits.

### Several links

- A message may hold several links. You get one preview per link, up to
  `telegram.max_pending_previews`; a message with more links becomes one list preview.
- A `.txt` document holds one link per line, at most 50. Empty lines and lines that start with `#`
  are ignored, and `https://` may be missing, as in `vimeo.com/76979871`. A video ID alone is not a
  link. The bot checks the links one after another and then sends **one preview for the whole list**:
  a single tap on **Archive** queues every accepted video.

A second message names every link that was not accepted and why: not a link, removed,
too many videos behind one link, a bot check, a site that did not answer, or a lookup that took
too long. When a site asks for a bot check, the bot stops asking it: the links of single videos are accepted without
their details and wait in the queue, channels and lists are refused with the time from which they can be read again. If
the videos do not fit your job limit, the bot queues as many as fit and tells how many it left out.

### Live streams

The preview says when a link is a stream:

- **Live now**: Archive starts a recording, from the beginning if the site still offers it.
- **Scheduled**: Archive plans the recording. It starts by itself; the reply names the start time.
- **Just ended**: the job waits until the site has published the final video and archives that.

The chat of a stream is recorded when `chat` is set in `config.yaml`. Of a playlist
or channel link only the first video is looked up, so send a stream's own link to record it live.

### When a link already has a job

The bot never creates a second unfinished job for the same video. If the job is yours, the reply
shows it with its state; a blocked job also gets a **Retry** button. For a list, the reply first says
what happened to all links and then shows up to 20 of your existing jobs, if necessary in several
messages; retry one of those with `/retry <id>`. The job keeps the options it was created with. If
somebody else asked for the video first, the reply only says that the server is already handling the
link. You get no result message for it, and no details about the other job. Administrators see every
job.

### Results

One progress message is created per job and edited as it moves through downloading, uploading and
verification. Repeated events are rate-limited. The final message contains the archive.org link, or
says in plain language what stopped the job and what to do next, with a **Retry** button. Error texts
of yt-dlp or the server are never sent; an administrator can read them with
`yt2aorg jobs show <id>`.

| The job stopped because | Next step |
|---|---|
| the site asked for a bot check again and again | wait some hours, then retry; a saved login of the site helps, see [below](#when-a-site-asks-for-a-bot-check) |
| it waits for a login (age-restricted, behind a login, or for members) | send it with the caption that the message names; the job then starts by itself, see [Videos that need a login](login-sessions.md). A login helps only the jobs of the user who sends it. For a job of the server, the message has the command for the server |
| the site shows the video only to certain accounts, or it is private | it is skipped, unless an administrator chooses otherwise for the channel |
| the login rests after a bot check or a refusal | the job continues by itself at the time in the message |
| the site does not say who may see the video, and gave no clear answer without the login | retry later, or an administrator keeps such videos on the server |
| the video is too large for the free space | the administrator frees space or raises `max_work`, then retry |
| archive.org holds only a part of the video | retry the job that was cut off there; `/history` shows it |
| the site did not answer | check the link in a browser, then retry |
| the data cap is used up | the job continues by itself in the next period, or as soon as the administrator has raised the cap and restarted the server |
| archive.org refused the collection | choose another collection, or the administrator asks archive.org for access |
| another video may just have been uploaded under the same item name | retry in a few hours |
| an item with the same public address may hold this video or another one | open the linked item and compare |
| the link is a direct link to a media file with a signature or token | send the address of the page that shows the video |
| the site wants fewer requests | wait some hours, then retry |
| archive.org's spam check refused the upload | do not retry it yet: the administrator sends archive.org's answer to info@archive.org. Until the job is retried or cancelled, no other video starts, and `/queue` says so to everybody |
| archive.org keeps refusing this upload, or accepted a file and does not list it | the administrator looks at archive.org's answer, or at the item, before anybody retries |
| archive.org is too busy | nothing to do: the job goes on by itself, also when the upload waits in the middle |
| the recording of a stream broke off | retry while the stream still runs |
| the server was stopped | nothing to do: the job starts by itself when the server runs again |
| an item on archive.org may not be ours | open the linked item and decide; it is never overwritten |
| the item holds a video or audio file that the site no longer delivers | open the linked item; if it is not complete, remove the named file there, then retry |

Every message about a job that has stopped says that it does not go on by itself. All reasons are in
[Why it stops, and when it goes on](why-it-stops.md).

An upload that was interrupted continues by itself, and **Retry** continues it too. Archive.org can need
hours to list new files. The job waits for that, for at most 24 hours after the upload, and `/job` says
so.

When an item exists and nothing proves that the job created it, open the linked item. If it is yours,
the administrator lets the job complete it with `yt2aorg jobs retry --item-is-mine <id>`; otherwise
send `/cancel <id>`.

A skipped job is finished and has no **Retry** button. If its reason no longer applies, for example
because a members-only video became public, send the link again.

A job that waits, for example for the next data-cap period, after a bot check or for a scheduled
stream, says so in its message: the reason and the time when it continues by itself. `/queue` and
`/job` show the same. All times are in UTC.

### When a site asks for a bot check

The server then leaves that site alone for one to two hours, longer when it happens again, and all
videos from it wait. Everybody who has such videos gets **one message**: which site, until when, how
many videos wait, and what helps. A second message says when the site answers again and the queue goes
on. Videos from other sites are not affected. You do not have to do anything, and sending or retrying
links does not make it faster. `/queue` shows the pause above the jobs, and the reply to new links
mentions it. Such a link asks the site nothing: a video can be archived without its details and waits like
the others, and a channel or list cannot be read until the pause ends.

If it happens often, add a login of this site with `/sessions`: it is used when the site asks, see
[Videos that need a login](login-sessions.md#how-yt2aorg-uses-it). For jobs of the server, the administrator saves one
there: `yt2aorg sessions add cookies.txt --site youtube.com`. Longer pauses between videos help as well
(`rate_limit.sleep_min` and `sleep_max` in `config.yaml`).

When archive.org rejects the server's keys, the server's cookies file is missing or its disk is full, the videos
are put **on hold** instead of failing one after the other. The message of the job that found out says what the
administrator has to do, and `/queue` shows it to everybody. Afterwards all jobs continue by themselves; nobody
has to retry.

When archive.org's spam check refuses an upload, nothing is sent there until an administrator decides. Live streams are
still recorded and wait on the server's disk. The administrators get a message with the refused upload, what waits, how
much room is left and the commands, another one before the room runs out, and one when uploads go on; `/queue` shows the
same. See [archive.org takes an upload for spam](../deploy/server.md#archiveorg-takes-an-upload-for-spam).

A server that is updated or restarted during a pause tells the chats that do not know about it yet.

## Commands

| Command | Meaning |
|---|---|
| `/start`, `/help` | Introduction and command list |
| `/queue` | The totals, then what runs, what comes next and what is blocked; at most 20 jobs |
| `/job <id>` | One job and its current result |
| `/retry <id>` | Queue a failed, blocked or cancelled job again, within your job limit; also for a job that waits for the data cap |
| `/cancel <id>` | Cancel one job |
| `/history` | Completed, failed, skipped, blocked and cancelled jobs, and those that wait for a login |
| `/sessions` | Your logins for age-restricted and members-only videos: list, `add`, `check <name>`, `remove <name>`; how to add one is in [Videos that need a login](login-sessions.md#2-give-it-to-yt2aorg) |
| `/stats` | Queue totals; administrators only |
| `/channels ...` | Add, list, pause, resume, remove or set watched channels |
| `/lang en`, `/lang hu` | Change the language until the server restarts; `language` in the configuration is permanent |
| `/check` | Readiness checks for tools, keys, data and storage, and how to repair what is missing; administrators only |
| `/web` | A login link for the [web interface](web-interface.md) with your own account and role. It works once, within 10 minutes |
| `/routes` | The [routes to video sites](../config.md#routes) with buttons to test and to switch them; administrators only |
| `/users` | The allowlist; administrators only |

`/help` lists only the commands you may use.

The bot never solves CAPTCHAs. After a bot check, a job tries once more with a fitting login of its user, if there is
one; otherwise the site is left alone, and the videos wait.
