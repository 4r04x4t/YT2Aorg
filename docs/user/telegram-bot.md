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
and Internet Archive collection. Use:

- **Archive** to enqueue one durable job per video.
- **Quality** to choose a lossless mux or separate original streams. YT2Aorg never transcodes.
- **Collection** to enter the explicit collection required for several videos.
- **Cancel** to discard the preview.

When [comments or chat replays](comments-and-chat.md) are turned on in `config.yaml`, the preview names
what will be archived with the video, and the result what was. If something is missing, the message says so;
the video itself is archived.

The buttons work until the preview expires (`telegram.preview_ttl`, 15 minutes by default) or the
server restarts. After that a tap answers that the preview has expired; send the link again.

If the site does not report the video as public, the preview says so: queued jobs publish only
public videos. The preview of a list, playlist or channel counts such videos among those it checked;
of a playlist or channel link that is only the first one.

### Several links

- A message may hold several links. You get one preview per link, up to
  `telegram.max_pending_previews`; a message with more links becomes one list preview.
- A `.txt` document holds one link per line, at most 50. Empty lines and lines that start with `#`
  are ignored, and `https://` may be missing, as in `vimeo.com/76979871`. A video ID alone is not a
  link. The bot checks the links one after another and then sends **one preview for the whole list**:
  a single tap on **Archive** queues every accepted video.

A second message names every link that was not accepted and why: not a link, removed or private,
members-only, too many videos behind one link, a bot check, or a lookup that took too long. When a
site asks for a bot check, the bot stops asking it and refuses its remaining links. If the videos do
not fit your job limit, the bot queues as many as fit and tells how many it left out.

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
| the site asked for a bot check | wait some hours, then retry; a cookies file or proxy can help |
| the video is age-restricted | the administrator sets a cookies file of an age-verified account |
| the video is for members only, or not reported as public | it is not published automatically; retry if it becomes public |
| the disk is too small | the administrator frees space or raises `max_work` |
| the data cap is used up | the job continues by itself in the next period, or needs a larger cap |
| archive.org refused the keys or the collection | the administrator fixes the keys or the account |
| an item on archive.org may not be ours | open the linked item and decide; it is never overwritten |

A skipped job is finished and has no **Retry** button. If its reason no longer applies, for example
because a members-only video became public, send the link again.

For a job that waits, for example for the next data-cap period or a scheduled stream, `/queue` and
`/job` show the reason and the time when it continues. All times are in UTC.

## Commands

| Command | Meaning |
|---|---|
| `/start`, `/help` | Introduction and command list |
| `/queue` | Waiting, running and blocked jobs |
| `/job <id>` | One job and its current result |
| `/retry <id>` | Queue a failed, blocked or cancelled job again, within your job limit |
| `/cancel <id>` | Cancel one job |
| `/history` | Completed, failed, skipped, blocked and cancelled jobs |
| `/stats` | Queue totals; administrators only |
| `/channels ...` | Add, list, pause, resume, remove or set watched channels |
| `/lang en`, `/lang hu` | Change the language until the server restarts; `language` in the configuration is permanent |
| `/check` | Readiness checks for tools, keys, data and storage; administrators only |
| `/users` | The allowlist; administrators only |

`/help` lists only the commands you may use.

The bot never solves CAPTCHAs or bypasses bot checks. A bot check backs off, pauses that site and asks
for a later retry; cookie sessions and proxy failover are added by the access-management milestone.
