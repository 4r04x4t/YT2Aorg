# ADR-0015: Web interface: one-time links, files instead of tables, setup mode

- Status: Accepted
- Date: 2026-12-23
- Plan decisions: D2, D9, D11, D14, D15
- Changes: [ADR-0005](0005-interfaces.md) (login by link also without Telegram),
  [ADR-0012](0012-telegram-authorization.md) (there are sessions now)

## Context

The server was usable only with a terminal or a Telegram bot, and refused to start without keys and
tools. Its first users have neither a bot nor experience with a terminal. The web interface has to be
the first thing that works, it handles credentials, and it must not weaken servers that are already in
use.

## Decision

1. **On by default, on `127.0.0.1:8091`.** Another address is accepted only when HTTPS is certain: an own
   certificate, or a reverse proxy that is named by address and reports `X-Forwarded-Proto: https`.
2. **A web interface that cannot start never stops a server that is ready.** Only a server that waits for
   its setup ends, because nobody could complete it.
3. **Login only by one-time link**, from `yt2aorg web login` or the bot's `/web`. There is no password and
   no user table. The terminal gives the local administrator (user 0), the bot the user of the allowlist.
   The secret stands behind `#` in the link and is sent in the body of a request, so no log, proxy or
   link preview sees it or uses it up.
4. **Links and sessions are small files in `<data>/web`**, not tables, because no migration was possible
   at the time. Only SHA-256 hashes are stored. A file lock tells whether a server runs. A connection to
   the port would prove nothing: after a crash another local user could listen there. For the same reason a
   starting server ends all unused links.
5. **Root becomes the owner of the data directory before it touches it.** Writing as root and giving the
   files away would let a service that was taken over lead the write anywhere with a symbolic link.
6. **The rules for links, previews, limits and ownership live in `core/app`** (`Intake`, `JobDesk`,
   `ChannelDesk`). The bot and the web interface share one `Intake`, so together they stay within the
   limits. Handlers contain no rules; every use case takes an `Actor` and decides itself. An actor uses only
   the login sessions of its own user, and a video that is not for everybody gets the same answer from
   `access.Guard` in both.
7. **Setup mode.** `app.Readiness` is a gate in front of the dispatchers and the observer. It opens once.
   Later problems are the business of single jobs and of the queue hold, but the watch goes on: while a
   required part is missing it is looked for every 15 seconds, so that a repair always counts without a
   restart. A full disk does not close the gate: the queue hold covers it, and it lets videos that are
   downloaded already be uploaded, which is what makes room again. With `web.enabled: false` there is no
   gate, and a server without a required part does not start.
8. **New keys are swapped inside the running `iarchive.Client`**, whose optional interfaces a wrapper would
   hide. `Archiver.ForgetKeyCheck` drops the answer about the old keys.
9. **The API sends codes and numbers, never sentences.** The page has the texts, in the same catalogs as
   the rest (D9). Slow lookups are resources with a state.
10. **Progress travels in the context** (`ports.WithProgress`), so ports, dispatcher and archiver keep their
    signatures. `app.ProgressHub` keeps the latest value and never waits for a subscriber.
11. **The title of a video is an optional field of the job options**, so it needs no migration either.

12. **A logout lasts, or it did not happen.** When the list of sessions cannot be written, for example on a
    full disk, it is deleted instead; when that fails too, nobody is logged out and the page says so. A
    login that cannot be stored works until the server ends, because a full disk is a reason to log in.
13. **Connections that only wait lock nobody out.** Half a request ends after 10 seconds. When all 256
    connections are taken, a new one replaces the oldest on which nobody is logged in. A limit per address
    would not help on `127.0.0.1`, which everybody shares behind a tunnel or a proxy.
14. **A list of links is read line by line, one list per user at a time.** The oldest open preview of a user
    makes room for a new one, because a page that was closed cannot discard it.
15. **The pause of a site after a bot check can be ended** by an administrator, and ends by itself at the
    start when the cookies file or `config.yaml` is newer than the pause.

Every request passes the same checks in this order: `Host` (DNS rebinding), HTTPS rule, route, origin
(`http.CrossOriginProtection`, and `Sec-Fetch-Site` for reads), session, rate limit, CSRF value, media
type and size. Then the use case decides about role and ownership. A foreign object and an unknown one get
the same answer. All answers, refusals too, carry a policy without inline code and with Trusted Types.
The log names route patterns, never addresses, queries or bodies.

## Consequences

- A new installation needs one command and a browser. An existing server that is complete works as before.
- A server on which ffmpeg is missing although `streams` is `mux` now waits instead of failing each video.
- Behind a tunnel the cookie is not `Secure`, because Safari refuses such cookies on `http://127.0.0.1`.
- **What remains:** cookies ignore the port. A program that the user runs on another port of `127.0.0.1`
  on the own computer gets the cookie when the browser visits it, and so does another local user of the
  server who takes port 8091 while YT2Aorg is stopped. That user can also leave a service worker in the
  browser, which then reads the archive.org keys when they are typed later and survives every logout. The
  page cannot defend itself: whoever owned the origin decides which page the browser shows. The user guide
  says so and recommends HTTPS where other people use the computer. Whoever has root on the server can create a login link; they can read the
  keys anyway.
- A role change needs a restart, as before, but it then applies to existing sessions at once.
- The built page is committed (`internal/adapters/web/dist`), so `go install` contains it.
