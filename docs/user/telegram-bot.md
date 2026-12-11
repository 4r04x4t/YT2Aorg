# Telegram bot

The self-hosted server includes an optional Go Telegram bot. It uses the same archive pipeline and
SQLite queue as the command line.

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

By default the bot uses long polling. To use a webhook, configure an HTTPS public URL and the local
reverse-proxy address:

```yaml
telegram:
  public_url: https://bot.example.org/telegram
  webhook_listen: 127.0.0.1:8090
```

YT2Aorg derives a `secret_token` from the bot token, registers it with Telegram and verifies the
matching request header in constant time. Webhook bodies are bounded and decoded before they reach
the Telegram library; malformed, oversized or unauthenticated requests never reach update
handlers. Terminate TLS in a reverse proxy in front of the loopback listener.

Each allowlisted user has bounded pending previews and active jobs. Link expansion, resolver
concurrency and preview time are capped independently; expired previews stop consuming capacity.
Defaults and overrides are documented in `docs/config.md`.

Known video sites use the normal yt-dlp flow. Other web links are administrator-only by default and
are preflighted for public DNS and redirect targets; loopback, private, link-local and reserved
addresses are refused. Set `telegram.allow_generic_urls` only to permit those same checked public
generic links for ordinary users.

## Archive

Send one or more links, or a `.txt` document with one link per line. YT2Aorg resolves each link and
sends a preview containing the title, site, duration, size estimate and Internet Archive collection.
Use:

- **Archive** to enqueue one durable job per video.
- **Quality** to choose a lossless mux or separate original streams. YT2Aorg never transcodes.
- **Collection** to enter the explicit collection required for multi-video links.
- **Cancel** to discard the preview.

One progress message is created per job and edited as it moves through downloading, uploading and
verification. Repeated events are rate-limited. The final message contains the archive.org link or
a localized, secret-free failure hint.

## Commands

| Command | Meaning |
|---|---|
| `/start`, `/help` | Introduction and command list |
| `/queue` | Runnable, active and session-waiting jobs |
| `/job <id>` | One job and its current result |
| `/retry <id>` | Queue a failed, blocked, session-waiting or cancelled job again |
| `/cancel <id>` | Cancel one job |
| `/history` | Completed, failed, skipped, blocked and cancelled jobs |
| `/stats` | Queue totals |
| `/channels ...` | Add, list, pause, resume, remove or set watched channels |
| `/lang en`, `/lang hu` | Change the current language |
| `/check` | Readiness checks for tools, keys, data and storage |
| `/users` | Administrator-only allowlist |
| `/proxies` | Administrator-only proxy listing with credentials masked |
| `/session list` | List your cookie sessions, expiry and active cooldowns |
| `/session remove <id>` | Remove your cookie session |

The bot never solves CAPTCHAs or bypasses bot checks. A bot check backs off and pauses that site;
eligible configured sessions and proxies can be rotated on retry. Age-restricted jobs wait in
`needs_session` until an age-verified session is configured and the job is retried.

To import your own session, send a Netscape-format `cookies.txt` document in your private chat
with the caption `/session add my-session youtube.com --age-verified`. Only use `--age-verified`
when that account is age verified; `--member` declares membership access. Import requires the
encryption key created by `yt2aorg setup`. Sessions are encrypted at rest and selected only for
the importing user's jobs. After import, use `/retry <id>` on a waiting job. To replace a session,
remove its ID first and import the new file.

Link previews use the sender's eligible session and proxy without storing the credentials in the
preview or job. Import a session first if the site requires login even to resolve the link.
Add `--channel=ID` to limit a session to jobs from that watched channel; unscoped sessions can
also be selected. Direct-link previews and jobs do not yet identify a channel and therefore cannot
use a channel-scoped session. Channel discovery uses matching stored sessions for yt-dlp
backfill and probes; the public RSS feed is fetched separately without these credentials.

Telegram receives the cookie file as a message; encryption in YT2Aorg does not protect it from
Telegram. Delete the message from your chat when appropriate and revoke the session with the
provider if it is exposed.
