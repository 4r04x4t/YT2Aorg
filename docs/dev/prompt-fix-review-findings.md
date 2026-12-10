# Prompt for MAI Code 2: stop, fix the review findings, and work differently from now on

Copy everything below the line into MAI Code 2. It is self-contained and replaces "keep going"
on any task prompt until its section 8 says you may resume.

---

**Stop feature work now.** Your work on YT2Aorg (<https://github.com/4r04x4t/YT2Aorg>) was
reviewed at commit `e311022` (branch `feat/m2-observer`, 8 commits, about 14,400 lines on top of
`main`). The code is mechanically sound: tests pass with the race detector, golangci-lint reports
0 issues, it cross-builds, new packages are at or above 90 % coverage, and you did not weaken any
gate. But the review found process failures and **43 confirmed defects, 16 of them high severity**:
one bad Telegram message or one failed notification stops the whole server, an interrupted upload
is never completed, a user can take over another user's channel, live recording cannot start, and
the observer drops videos and ignores bot checks. They must be fixed **before** any further
feature work, including the M9–M16 tasks you were also given.

Do sections 1–7 in order. Section 8 says when and how to resume. Rules in section 9 apply to all
your future work on this repository.

## 1. Secure your work first (10 minutes, no code changes)

1. `git status -sb`. You have uncommitted changes (`internal/adapters/ytdlp/live.go`,
   `internal/core/app/live.go`, `internal/core/ports/ports.go`, `internal/wire/shared_archiver.go`,
   tests, and the new `internal/adapters/avatar/`). Bring them to a state that compiles and passes
   `make check`, then commit them on `feat/m2-observer` as normal small commits. If they cannot
   pass yet, commit them on a new branch `wip/m2-live-chat` instead. Never discard them.
2. **Push every branch you created**: `git push -u origin feat/m1-server-telegram
   feat/m2-observer` (and the wip branch). Until now nothing was pushed: your work had no backup
   and CI never ran on it.
3. **Stop switching branches in the shared folder.** Another agent and the owner use the
   project folder you were started in. Create your own working copy once and work only there:
   `git worktree add ../YT2Aorg-mai feat/m1-server-telegram`. Leave the shared folder on `main`
   with a clean tree when you are done moving.

## 2. Repair the branch order

You stacked M2 on an unmerged M1 and never tagged v0.1.0. Fix the order:

1. In your worktree: `git fetch origin`, then rebase `feat/m1-server-telegram` on `origin/main`
   (commit `9e1e857` "docs: add the handoff prompt for tasks M9-M16" is already on `main` as
   `7ffc4e4`; let the rebase drop the duplicate).
2. Push, open a pull request "M1: self-hosted server and Telegram bot", and make CI green on
   Linux, macOS and Windows. Windows has never run your code: expect path, permission and
   process differences and fix them properly (build tags or portable code, not `t.Skip`).
3. Apply the fixes from sections 3–6 that touch M1 code as **new small commits on that branch**
   (do not rewrite the eight existing commits; from now on commits follow section 9).
4. Merge M1 only when its "Done when" is literally true. The part "sending a link to the bot ends
   with the archive.org link" needs the owner's bot token and Internet Archive keys: write the
   exact owner steps in `docs/deploy/server.md` and the pull request, and **do not tag v0.1.0
   until the owner confirms** they ran them.
5. Then rebase `feat/m2-observer` on the new `main`, open its pull request, apply the M2 fixes,
   and repeat. Only one task branch is open at a time.

## 3. Defects found: fix each with a failing test first

**F1 — The observer runs once per download worker (high).**
`internal/wire/server.go`: the `app.Observer` is created and started inside the
`for _, owner := range owners` loop, next to the dispatcher. With `threads.downloads: N` there are
N observers scanning every channel every 30 seconds: N times the requests to YouTube (a bot-check
risk, against D33) and N scanners racing to enqueue the same videos. The accounting is also
wrong: `components := workers + 1 (+1 for Telegram)` but `2 × workers` goroutines send to
`results`; shutdown returns after `components` results and does not wait for the rest.
- Fix: exactly one observer, one bot transport and one site cool-down per process, created
  outside the loop; N dispatchers. Wait for **every** goroutine you start (`sync.WaitGroup` or an
  `errgroup`-style helper), and cancel the others when one fails.
- Tests: with 1 and with 3 workers, a fake feed counts scans per interval (must be 1 per channel);
  shutdown returns only after all goroutines ended (goroutine count returns to baseline); a
  failing component stops the rest and its error is returned.

**F2 — `yt2aorg serve` starts silently and uselessly (medium).**
With no bot token, no Internet Archive keys, no tools and no channels it prints one line
("Starting the self-hosted server…") and runs forever. Every job would later fail on upload.
- Fix: a startup report through the logger and on stdout, localized: version, data directory and
  database path, workers, yt-dlp / Deno / ffmpeg versions, Internet Archive keys found and their
  source (never the keys), Telegram bot on or off and why, number of allowlisted users, number of
  watched channels, caps. **Refuse to start** (exit code 1 with a hint to run `yt2aorg setup`)
  when yt-dlp is missing or no Internet Archive keys are configured; warn, but start, when the
  bot is disabled.
- There is no way to enqueue without the bot: add `yt2aorg jobs add <url>... [--collection]`
  using the same link normalization as `archive` (`internal/cli/links.go`) and the same
  collection rule (D17).
- Tests: each refusal and each warning; `jobs add` with a video, a `list=` link, a channel, a bare
  `@handle`, and more than one video without a collection.

**F3 — Ad-hoc logging (medium).**
`internal/wire/server.go` prints observer errors with `fmt.Fprintln(os.Stderr, "yt2aorg
observer:", err)`; there is no structured log, no levels and no job ID.
- Fix: `log/slog` created in `wire` and injected (handler text or JSON from `log.format`, level
  from `log.level`); one line per job state change with job ID, site and identifier; observer,
  dispatcher, bot transport and live recorder log through it. Never log message text, tokens,
  cookies, proxy URLs or signed URLs.
- Test: run a scripted job through fakes with a seeded marker secret in the token, cookie path
  and proxy; scan the log buffer; it must contain the job ID and none of the markers.

**F4 — One 1,337-line file for the bot in the core package (medium).**
`internal/core/app/telegram.go` holds commands, callbacks, previews, progress, authorization and
formatting together; the package's coverage fell from 96.5 % to 90.5 %.
- Fix: move it to its own package `internal/core/app/bot` (or `internal/core/bot`) and split by
  concern, each file under about 400 lines: `auth.go` (allowlist and roles), `commands.go`,
  `callbacks.go`, `preview.go`, `progress.go`, `format.go` (escaping and length limits),
  `notifier.go`. No behaviour change in the same commit; tests move with the code.
- Then raise coverage of the new package to ≥ 95 % with the authorization matrix in section 4.

**F5 — Wiring coverage fell from 81 % to 72 % (medium).**
`internal/wire` now contains the server assembly, which is where F1 lived, untested.
- Fix: tests that build the server with fake adapters (the `System` struct already allows
  injection; extend it instead of calling real constructors) and cover start, stop, a failing
  component, bot on and off, and worker counts 1 and 3. Target ≥ 90 %.

**F6 — No architecture decision records (medium).**
You added a job state machine, leases, a SQLite schema with migrations, the bot's authorization
model, the observer's scheduling and the live segment format without a single ADR.
- Fix: add `docs/adr/0010…0014` (one each): job states and allowed transitions, who may make
  them, lease expiry and how a late worker is prevented from uploading twice; store schema and
  migration policy; bot roles, first-admin bootstrap and what is never logged; observer schedule,
  limits and time zone; live segments (naming, ordering, resume, gaps). If writing an ADR shows
  a gap in the code, fix the code.

**F7 — Everything was tested with one worker (medium).**
F1 went unnoticed because no test sets `threads.downloads` above 1.
- Fix: every test of the dispatcher, the server wiring, the observer and the live recorder that
  involves concurrency runs with 1 and 3 workers (table-driven). Run
  `go test -race -count=20 ./internal/...` once and fix what it shows.

**F8 — Commit size (process).**
Your commits are 700 to 3,500 lines (the Telegram commit is 3,480). They cannot be reviewed.
From now on: section 9, rule 4.

### Telegram bot: confirmed by a security review with probes (T1–T12)

Each was reproduced by driving `app.TelegramBot` against a real `sqlstore` with fake clients, or
read end to end. Line numbers are at commit `e311022`.

**T1 — Any error while handling one update shuts down the whole server (high).**
`internal/adapters/telegram/transport.go:233-238` pushes the handler's error to `t.failures`,
`Run` returns it, and `serve` cancels every dispatcher and the observer
(`internal/wire/server.go:124-131`). A test even asserts this. Triggers available to a plain
`user`: `/retry` on a queued job ("job not found", `telegram.go:570-572`), `/cancel` on a
cancelled job (590-592), `/channels add javascript:x coll`, a stale callback whose answer fails
(667-669); also any Telegram 429 or network error on send or edit, an oversized document, or a
callback without an accessible message. One message stops all archiving.
- Fix: a per-update error never reaches `Run`. Log one sanitized line, answer the user with a
  localized generic error, and map validation and store errors ("not found", "already
  cancelled", "bad link") to specific localized replies. Only a failure of the transport itself
  (cannot poll after backoff, listener died) ends `Run`. Replace the test that asserts the old
  behaviour.

**T2 — A failed notification fails the archive job and stops the server (high).**
`internal/core/app/dispatcher.go:133-139, 241-246, 307-313`: when `Notifier.Complete` errors, a
job whose **upload already succeeded** goes through `Store.Fail` and is re-queued (a duplicate
upload attempt, against D31), and the error stops `Dispatcher.Run` and the server. When
`Notifier.Progress` errors, the running download is cancelled and counted as a failed attempt.
A user who deletes the progress message or blocks the bot, a 429, or a network blip is enough.
A retry that re-sends an unchanged text hits Telegram's "message is not modified" and fails again.
- Fix: notifications are best-effort and never change a job's outcome. Treat "message is not
  modified" as success; on "message to edit not found" send a new message; honour `retry_after`;
  log failures. Tests: notifier that errors on every call → the job still completes exactly once.

**T3 — A normal user can take over another user's channel (high).**
`internal/core/app/channel_manager.go:38-66` has no ownership check and
`internal/adapters/sqlstore/channels.go:36-51` overwrites `user_id`, `chat_id`, `collection`,
options, the paused flag and the daily counters on conflict. Probe: admin adds a channel with
`admin_coll max-videos=1`; a user's `/channels add <same url> user_coll` succeeds and the row
becomes the user's, with the counters reset. The user now controls where that channel is archived.
- Fix: `Add` reads the existing row and rejects unless the caller owns it or is an admin; an
  upsert never changes the owner or resets counters. Add the case to the authorization matrix.

**T4 — Messages can exceed Telegram's limit (medium).** `telegram.go:32, 909-919, 1099-1112`
caps each field at 8,000 runes; Telegram allows 4,096 UTF-16 units per message. A 7,000-character
title makes the preview fail to send, which through T1 stopped the server. `/queue` with long URLs
has the same problem. Fix: cap each external field (about 200 runes) and the final message at
4,096 UTF-16 units; paginate lists.

**T5 — No per-user limits (medium).** A link that resolves to 20,000 entries plus one Archive
tap enqueued 20,000 jobs. Previews never expire and each keeps its full entry list; `lastEdit` is
never pruned; every update runs in its own goroutine and each message can start up to 50 yt-dlp
runs with no timeout or concurrency cap; `/channels … interval=1ns` is accepted.
Fix: per-user caps on pending previews, queued jobs and entries per link (configurable); preview
expiry; a semaphore and a timeout for resolves; a minimum channel interval (for example 5 minutes).

**T6 — Proxy credentials and the cookies path are stored in plaintext in the database
(medium).** `telegram.go:250, 706-709`, `server.go:178-185`: the `jobs.options` column holds
`"proxy":"socks5://user:password@host:1080"`. Fix: never serialize `Fetch.Proxy` or
`CookiesFile` into a job; resolve them from configuration (later from the secret box) when the
job runs. Add a test that scans the database bytes for a seeded marker.

**T7 — Chat type is not checked; edited messages run as new ones (medium).** An allowlisted user
in a group makes the bot post previews, `/queue` (all jobs for an admin), `/users` and
completion links to every member, and the group becomes the stored `chat_id`. Fix: accept only
private chats (`chat.id == from.id`); ignore `edited_message`.

**T8 — Bot users can submit links to internal addresses (medium).** `http://127.0.0.1:8080/admin`
and `http://169.254.169.254/latest/meta-data/` were previewed and enqueued; the preview echoes the
page title and an archive run would upload the content. Fix: for links that are not a known video
site, resolve the host and refuse loopback, private, link-local and unspecified addresses (also
after redirects, with yt-dlp's `--no-check-certificates` never set); make generic sites
admin-only or configurable.

**T9 — `sendText` strips every newline (low).** `/stats` renders as
"Total: 1Queued: 0Active: 0…". Fix: sanitize interpolated values, not the finished message.

**T10 — Webhook handling relies on the library's defaults (low).** The secret header is compared
with `!=`, a bad request returns 200 and logs a line (log flooding), and on a decode failure the
raw update is logged, which can include message text from people who are not allowlisted.
Fix: your own handler in front: `subtle.ConstantTimeCompare`, 401 on mismatch,
`http.MaxBytesReader`, and an errors handler that never logs payloads.

**T11 — yt-dlp and ffmpeg inherit the bot token (low).** Child processes get `os.Environ()`,
including `YT2AORG_TELEGRAM_TOKEN`, while they parse untrusted content. Fix: build the child
environment from an allowlist (PATH, HOME, locale, proxy variables you set yourself), or unset the
token variable right after reading it.

**T12 — Smaller gaps (low).** Hardcoded English (`telegram.go:655, 1326-1335, 446, 918, 1083`;
`server.go:205-209`); `/stats` and `/check` show global totals, configuration and tool paths to
plain users; the "awaiting collection" state swallows every message, including `/help`, with no
timeout; `/retry` also re-queues `done` and `skipped` jobs, against the docs; titles keep bidi and
zero-width characters and Telegram auto-links URLs, mentions and commands inside them.

### Observer, live recorder and service files: confirmed by a review with probes (O1–O14)

Probes ran against a copy of commit `e311022` with real yt-dlp 2026.10.26, ffmpeg, Deno 2.9.8 and
systemd; nothing was sent to YouTube or archive.org. Unit tests pass, but **end to end these
features do not work yet**.

**O1 — Live recording can never start (high).** `internal/adapters/ytdlp/live.go:220-228` passes
`--wait-for-video` without its value, so yt-dlp takes `--live-from-start` as the value and exits
with "invalid time range to wait for video". The fake yt-dlp in the tests never parses arguments.
- Fix: `--wait-for-video <min>-<max>`. Add a test that runs the **real** argument list through
  yt-dlp's option parser (for example with `--simulate` on an invalid local URL, checking it gets
  past parsing). Re-check the design: `-f bv*+ba/b -o -` with `--live-from-start` does not give one
  muxed stream on stdout; let yt-dlp write files and segment them, or record video and audio
  separately, and prove it with an integration test behind `-tags integration`.

**O2 — The live segment store is never wired (high).** `internal/wire/server.go:59` builds
`sharedArchiver{w, cfg, paths}` without `segments`; `LiveArchiver.validate()` then fails every
live job with "live segment store is nil". Only a test sets it. Fix: wire it in `serve()` and add
a server-level test that runs a live job through fakes.

**O3 — Overnight quiet hours silence a channel forever (high).**
`internal/core/app/schedule.go:152-163`: with `22:00-06:00` (the example in
`docs/user/channels.md`), every time of day is "quiet". Fix: for a window that wraps midnight,
quiet when `now >= start || now < end`; table tests for inside, outside, both edges and both
daylight-saving days.

**O4 — The systemd unit crashes Deno (high).** `deploy/systemd/yt2aorg.service:38`
`MemoryDenyWriteExecute=true` is inherited by child processes and makes Deno abort (reproduced
with `systemd-run`), so YouTube downloads fail under the service. Fix: remove that line and say
why in a comment; keep the rest of the hardening. Add a CI job that starts the unit in a
container or VM and runs `yt2aorg check` **and** `deno eval "1"` under the unit's sandbox.

**O5 — The observer hammers the site and ignores bot checks (high, against D33).**
`internal/core/app/observer.go:168, 230, 139-143`: `--backfill` is never cleared, so every scan
lists every section again; yt-dlp probes every item **before** looking at the ledger (50 probes
per scan, three scans in a row, in the probe); a bot-check error is only collected and the loop
moves to the next item, with no cool-down. Fix: consult the ledger and unfinished jobs before
any probe; store "backfill done" per channel and section; on `ErrBotCheck` abort the scan, pause
the site through the shared cool-down and back off exponentially.

**O6 — Videos are silently lost (high).** `observer.go:114-126, 277-279` saves the feed's
`ETag`/`Last-Modified` before the items are handled. An item whose probe fails or that is over
the daily limit gets no ledger entry; the next request answers 304 and it is never seen again.
Fix: keep a `pending` ledger state for every seen item and process pending items on every scan,
or save the validators only after every item is durably recorded. Tests: transient probe error
then success; daily limit 1 with two new videos over two days.

**O7 — Resuming a live recording corrupts it (high).**
`internal/adapters/sqlstore/live_segments.go:117-127`, `internal/adapters/ytdlp/live.go:53-54,
184-186, 220-241`: ffmpeg restarts at the lowest not-uploaded number with `-y` and overwrites an
existing segment; the file ffmpeg is still writing is treated as closed and uploaded; a later
real segment with the same number is deleted without upload; `--live-from-start` on resume
records the beginning again; `live_from_start` is just "sequence is 1" and the first timestamp is
the time the recording **ended**; gaps are not stored. Fix: never reuse a number that has a file
or a row; upload leftovers before starting ffmpeg; a new run prefix per attempt; take
from-start and the first timestamp from yt-dlp/ffprobe data; store gaps explicitly; tests with
real ffmpeg on generated test input (`-f lavfi`), no network.

**O8 — `install.ps1 -Service` very likely fails (high, not run: no PowerShell here).**
`deploy/install.ps1:140, 147, 238` assigns to `$home`, PowerShell's read-only `$HOME`; the
default install directory is the administrator's own profile, which the `LocalService` account
cannot read. Fix: rename the variable, default to `$env:ProgramFiles\YT2Aorg` for services, and
run the service path in the Windows CI job.

**O9 — Whole-row upserts undo commands (medium).** `observer.go:123, 148`,
`sqlstore/channels.go:35-52`, `channel_manager.go:57-62`: a `pause` or `remove` issued during a
scan is undone when the scan writes its stale copy back; `channels add` on an existing channel
resets the daily counters and the feed validators and changes the owner. Fix: column-scoped
updates (scan state separately from policy); `Add` on an existing channel fails or merges.

**O10 — One observer per download worker** (same as F1; confirmed).

**O11 — Live recording has no disk bound and skips the guards (medium).** Uploads run inside the
poll loop while ffmpeg keeps writing: when upload is slower than real time, closed segments pile
up (against D21). The live path skips the policy check, the disk and data-cap claims, and the
incomplete-item rule (it appends to an existing item without media, against D31). The job
directory is never removed. Upcoming streams are queued with "run now", so with one worker a
scheduled stream blocks the whole queue until it starts. Fix: pause recording with a recorded gap
when more than one closed segment waits; reuse `claim`, `charge` and the policy checks; remove the
directory at the end; schedule upcoming streams at their start time.

**O12 — The OpenRC script loses its environment (medium).** `deploy/openrc/yt2aorg:12` sets
`supervisor_args`, which OpenRC does not read (`supervise_daemon_args`, `respawn_delay`), so
`YT2AORG_HOME` and `IA_CONFIG_FILE` are never set. `install.sh --service` needs `useradd` or `pw`
and dies on stock Alpine. Fix both and test in an Alpine container.

**O13 — The installer runs setup as root inside the service account's home (medium).**
`deploy/install.sh:189-197, 342-349`, `deploy/install.ps1:238-244`: root runs
`<service home>/bin/yt-dlp --version` and `deno --version`, files owned by the service user. A
compromised service account gains root on the next upgrade. Fix: run setup as the service user
(`runuser`, `su -m`, `daemon -u`), or keep the tools in a root-owned directory.

**O14 — Feed and probe data is trusted (low).** `internal/adapters/rss/rss.go:157-170`,
`observer.go:230, 280, 379-397`, `ytdlp/live.go:232`: the feed parser returns
`http://169.254.169.254/…` and `file:///etc/passwd` as item links and `../../etc` as a video ID,
the observer hands the link to yt-dlp, and the ID goes unescaped into the ffmpeg file pattern (a
crafted ID writes outside the job directory). The client follows redirects to any host. The
daily byte limit counts unknown sizes as 0 and overflows. Fix: build the watch URL yourself from a
validated 11-character ID; refuse redirects away from YouTube; sanitize IDs before file names;
saturating addition and a stated policy for unknown sizes.

**Also:** `docs/deploy/server.md:58` tells users to put the bot token in the "service
environment"; say `EnvironmentFile=` with mode `0600` (an `Environment=` line and the Windows
registry are readable by local users). A daily cron at 02:30 is skipped or doubled on
daylight-saving days. The FreeBSD `rc.d` script has no restart or log redirection.

**Sound, keep:** `--` before URLs, no shell, the proxy kept out of arguments, process-group kill
on Unix, stream copy only, the 2 MiB and 30 s limits on feeds, entity expansion refused, the rest
of the systemd hardening.

### Job queue and dispatcher: confirmed by a review with probes (Q1–Q12)

The store itself is solid (see "Sound" below). The dispatcher's **failure policy** is the weak
part: notifier errors, a lost lease and shutdown are turned into job failures or a server exit,
and one `attempts` counter drives retries, the bot-check ladder and deferrals.

**Q1 — An interrupted upload is never completed (high).**
`internal/core/app/dispatcher.go:126-185` with `archive.go:195-199`, `report.go:43-55`: after a
`kill -9`, a lease takeover or an upload error in the middle of an upload, the next attempt finds
the job's **own** partial item on archive.org and stops: `skipped / already archived` when the
media file went first (the item is left with one file), `blocked / incomplete item` when
`info.json` went first. The dispatcher knows the job reached `uploading` with a recorded
identifier and does not use it. Fix: when a job that reached `uploading` or `verifying` is
leased again, resume into its own identifier: compare the expected file list with the item and
upload what is missing. Report "already archived" only when the item is complete or was not
created by this job. Test with a fake archive that accepts one PUT per file and a crash after
each file.

**Q2 — Notification errors are job failures and bypass the attempt cap (high).** Same as T2;
additionally the probe showed six rounds with `MaxAttempts=2`, each re-running the job. The
existing test `TestDispatcherRetriesNotifierAndRecoveryErrors` asserts this behaviour: replace
it. Order must be: persist the final state, then notify best-effort.

**Q3 — Cancelling a job just before it ends stops the server (high).**
`dispatcher.go:314-316, 300-305, 118-120`: `ErrJobLeaseLost` returned by `Complete` or `Fail`
propagates out of `Run` ("complete job: job lease lost") and the next queued job is never
processed. The window is up to one heartbeat (30 s) at the end of every job. Fix: a lost lease
is a normal outcome everywhere; **no per-job error may end `Run`**.

**Q4 — Live jobs cannot run under `serve`** (same as O2).

**Q5 — `attempts` counts leases, not attempts, and takeover has no cap (medium).**
`dispatcher.go:105-123, 320-330`, `sqlstore.go:168`: a job deferred only because its site is
paused reached 3 attempts without ever running, so its first real bot check skips ladder steps;
a graceful release counts as an attempt; 50 crash-and-expire cycles gave `attempts=50` and the
job was still leasable (a job that kills the process loops forever). Fix: check the site pause
before leasing, or add a store "defer" that does not count; do not count releases; enforce the
cap inside `Lease` (move the job to `failed` with a clear reason).

**Q6 — The bot-check pause is far too short, forgotten on restart, and keyed by host name
(medium, against D33).** `dispatcher.go:280-301, 362-386, 522-528`: the first pause is 30–60 s and
the whole ladder is over in under 8 minutes; it lives in memory only; `youtu.be`,
`m.youtube.com`, `music.youtube.com`, `youtube.com` and `www.youtube.com` are five different
keys. Fix: a separate bot-check cool-down measured in hours and growing, stored in the database,
keyed by yt-dlp extractor or registrable domain.

**Q7 — A used-up data cap blocks the job forever (medium).** `dispatcher.go:264-266`,
`report.go:62`: `ErrDataCap` becomes terminal `blocked` with no retry time; forty days later
nothing happens, and enqueueing the same link returns the stuck job. Fix: fail with the retry
time set to the start of the next period, not counted as an attempt, and pause the queue until
then.

**Q8 — The pause between videos is skipped in server mode (medium, against D36).**
`dispatcher.go:75-93`: `rate_limit.sleep_min/max` only applies inside one `ArchiveMany` call;
the dispatcher runs one video per call, so five queued jobs ran in 5 ms with no pause. Fix: apply
the pause between consecutive jobs for the same site in `Dispatcher.Run`.

**Q9 — Shutdown loses results and leaves leases held (medium).** `dispatcher.go:165-167,
249-318`: when the context is cancelled just as a run succeeds, the `done` result is thrown away
and the job is re-queued; the final write uses the cancelled context, so the lease stays held for
its full time. Fix: when the result is in hand, finish with `context.WithoutCancel` and a short
timeout. (Goroutine accounting: see F1.)

**Q10 — Proxy password in plaintext in the database** (same as T6): store a reference such as
"use configuration" and resolve it when the job runs; this also stops stale credentials from
being frozen into queued jobs.

**Q11 — The first error while building the runner is cached forever (low).**
`internal/wire/shared_archiver.go:25-40`: `sync.Once` keeps the error, including a cancelled
context from whoever called first; afterwards every job fails and burns its attempts. Fix: a
mutex with retry on error, built with a context that is not tied to one request.

**Q12 — Smaller verified issues (low).** Migration race on first open (the version is read
outside the transaction: 121 of 300 concurrent first opens failed with "table jobs already
exists"); `preparePath` changes the mode of an **existing** parent directory to `0700` (an
absolute `server.database: /var/lib/x.sqlite` as root would lock `/var/lib`): only set the mode of
directories you create; `jobs retry` of an old job while a newer one has the same link returns
the raw "UNIQUE constraint failed"; `%` and `_` in `jobs list --query` are not escaped;
`TestServeOpensQueueAndStopsOnContext` is flaky (failed 3 of 5 under `-race -count=5`); finished
jobs are never pruned (add a retention setting).

**Tests that assert wrong behaviour or prove nothing — rewrite them:**
`TestDispatcherRetriesNotifierAndRecoveryErrors` (asserts Q2);
`TestDispatcherRecoversEveryActiveStateWithoutDuplicateUpload` (the fake decides the outcome and
no job is ever left in an active state); the concurrent-lease test (uses one connection: use
several handles); the wire test that injects `segments` by hand (hides O2); the transport test
"handler failure" (asserts T1).

**Sound, keep:** leasing is one atomic `UPDATE … RETURNING` (6 handles × 300 jobs × 3 runs under
`-race`: no duplicate, no busy error); `Heartbeat`, `Update`, `Complete` and `Fail` check owner
and unexpired lease; all four active states can be leased again after expiry; SQL is fully
parameterized; WAL, busy timeout, immediate transactions; database, `-wal` and `-shm` files are
`0600`; migrations are transactional and versioned; `List` is bounded; backoff cannot overflow.

### Order of repair

1. **Server survives everything**: T1, T2/Q2, Q3 (no per-update, per-notification or per-job
   error ends the process).
2. **No lost or duplicated work**: Q1, Q9, O6, O7, Q5, Q7.
3. **Authorization and data exposure**: T3, T7, T6/Q10, T8, O13, T11.
4. **Do not hammer sites**: F1/O10, O5, Q6, Q8, T5.
5. **Features that do not work at all**: O1, O2/Q4, O3, O4, O8, O12.
6. Everything else, then F2–F7 and the audits in section 4.

**Verified as fine, keep as is:** the allowlist is checked first and unknown senders get silence
with nothing logged; callback tokens are 96-bit random and bound to the user; no `parse_mode` is
used, so there is no entity injection; the token file must be `0600` in a `0700` directory and no
flag or config field carries the token; the webhook requires `https` and registers the secret;
documents are bounded (1 MiB check plus a limited reader); there is no first-admin bootstrap to
race, the configuration must name an admin; update conversion is nil-safe; the SQL `IN (…)` built
by concatenation in `internal/adapters/sqlstore/sqlstore.go` only joins `?` placeholders; your
lint suppressions state a reason; the database file is created `0600` in a `0700` directory.

## 4. Audit your own code against these checklists, then fix what you find

The review above was a first pass. Do each audit as a separate step, write the findings into the
pull request (file, line, what, fix), and fix every one with a test.

**A. Telegram bot (security)**
- Authorization matrix test: every command and every callback × roles `admin`, `user`, not
  allowlisted × own job and someone else's job × private chat, group chat, channel post, edited
  message, forwarded message. A user must not retry, cancel or read another user's job through
  forged callback data; admin commands are checked in the use case, not only in the menu.
- User ID versus chat ID: authorization is by the **sender's user ID**; a group where an
  allowlisted user is present must not become a way in for others.
- First-admin bootstrap cannot be raced or replayed; an empty allowlist means nobody, not everybody.
- Token: never in logs, errors (`%v` of a request or URL that embeds the token), process
  arguments or the database; a test seeds a marker token and scans all of them.
- Webhook mode: the `X-Telegram-Bot-Api-Secret-Token` header is required and compared in constant
  time; request size limit; read, write and idle timeouts; the listener binds to loopback unless
  configured otherwise.
- Text from websites (titles, uploader names, error messages) is escaped for the parse mode you
  use and cut to Telegram's length limits; test with HTML, MarkdownV2 metacharacters and control
  characters.
- `.txt` link lists: size cap, line cap, content type check, and each line goes through the same
  link normalization and collection rule as the command line.
- Abuse limits: per-user pending-job limit and per-user rate limit for previews (each preview
  runs yt-dlp).
- Malformed updates (nil message, nil sender, unknown callback) never panic.
- Every string sent to a user comes from `internal/core/i18n` in English and Hungarian.

**B. Job store and dispatcher (exactly once)**
- Leasing is one atomic operation (`BEGIN IMMEDIATE` or a single `UPDATE … RETURNING`), with an
  index that serves it; concurrent leasers never get the same job (test with 8 goroutines,
  `-race -count=20`).
- A worker whose lease expired while it was still uploading must not complete, update or
  heartbeat the job: every write carries the owner and a lease generation (fencing token), and
  the store rejects stale ones. Test: expire a lease mid-upload, let a second worker take it,
  then let the first one finish; exactly one completion and one upload.
- Kill at every state (`leased`, `downloading`, `uploading`, `verifying`) and restart: the job is
  picked up again; nothing stays stuck; attempts increase; backoff is capped and cannot overflow.
- Illegal state transitions are rejected by the store.
- Bot check: all work for that site pauses for every worker; `ErrDataCap` waits for the next
  period; the ladder ends in "needs attention" plus a notification.
- A job is always one video; playlist and channel links are expanded before enqueueing.
- Migrations are transactional and tested from an empty file and from each older version;
  `List` is paginated and bounded; time is stored in UTC.
- Graceful shutdown finishes or releases the current job and leaves no lease held.

**C. Observer, live recorder, service files**
- Feed fetching: `https` only, fixed host, channel ID validated (`UC` + 22 characters) before it
  enters a URL, response size cap, timeouts, conditional requests, backoff with jitter on errors.
  Links found in a feed are normalized through `internal/core/links` and only YouTube video IDs
  are accepted; a crafted feed cannot enqueue arbitrary URLs or internal addresses.
- Daily limits survive restarts and are counted in a stated time zone; quiet hours are tested
  across a daylight-saving change; no duplicate job after a restart.
- Live recorder: argument slices only, `--` before URLs, no transcoding flags (D28), process
  groups killed on cancel for both yt-dlp and ffmpeg, segment names generated by you (never from
  remote data), at most one closed segment on disk (D21), back-pressure when uploads are slower
  than recording, no re-upload after a crash, gaps recorded, `live_from_start: false` and the
  first captured timestamp when the start is gone (D35), members-only streams follow D26.
- Service files: the systemd unit has `NoNewPrivileges`, `ProtectSystem=strict`, `ProtectHome`,
  `PrivateTmp`, a dedicated user or `DynamicUser`, explicit `ReadWritePaths`, and no secret in the
  unit or in `ExecStart`; the token and keys come from an `EnvironmentFile` or credentials file
  with mode `0600`. The same care for OpenRC, FreeBSD `rc.d`, launchd and the Windows
  instructions. `install.sh --service` and `install.ps1 -Service` never write a secret into a
  world-readable file and pass `shellcheck`.

## 5. Things the task asked for that you must show, or build

Check each against `docs/dev/next-tasks-prompt.md` (M1 and M2) and report present, missing or
partial: preview card buttons **Quality** and **Collection**; `/check` and `/users`; progress
message edit throttling; webhook mode; website text sanitized before sending; WebSub push with
signature verification; availability-change detection (public → members-only, deleted);
streamlink adapter (optional); live chat JSON, avatar archive and replay page (your uncommitted
work); "at most one closed segment on disk" test; a seven-day fake-clock run with no duplicate.

## 6. Verification you must run and paste into the pull request

1. `make check` summary; coverage per changed package, before → after.
2. `go test -race -count=20 ./internal/core/app/... ./internal/adapters/sqlstore/...
   ./internal/wire/...`.
3. `GOOS=windows`, `darwin`, `freebsd` builds; CI green on all three test systems.
4. Manual run in a temporary `YT2AORG_HOME`: `yt2aorg serve` with nothing configured (must refuse
   and say why), with keys but no token (starts, says the bot is off), with
   `threads.downloads: 3` and one fake channel (one scan per interval); `yt2aorg jobs add`,
   `jobs list`, `jobs cancel`.
5. The list of findings from section 4 with the commit that fixed each.

## 7. Report format

One report per pull request: what changed; F1–F8 status (fixed in which commit, with which test);
audit findings A, B, C and their fixes; section 5 table; section 6 evidence; ADRs added;
suppressions added; open questions; owner steps.

## 8. When you may resume feature work

Only when all of this is true:
- M1 is merged to `main` through a green pull request, and v0.1.0 is tagged after the owner's
  confirmation (or the owner told you to continue without the tag);
- M2 is rebased on `main`, has its own green pull request, and sections 3–6 are done for it.

Then continue **in order**: finish M2 → M3 → … → M8. The M9–M16 prompt starts with a check of
which earlier tasks are merged: follow it literally and do not start a task whose "Needs" column
is not merged.

## 9. Rules for all future work (these prevent the failures above)

1. **Own working copy.** Work only in your own `git worktree`; never switch branches or leave
   uncommitted files in a folder someone else uses. `git add <paths>`, never `git add -A`.
2. **Push early, always under CI.** Push after the first commit of a branch and after every work
   session; open the pull request immediately; never have local-only work at the end of a session.
3. **One task at a time, merged before the next.** No stacking. If you are blocked on the owner,
   stop and report.
4. **Small commits.** One concern, normally under 400 changed lines including tests, tests in the
   same commit as the code, Conventional Commits with the package as scope. Order: domain and
   port → adapter → use case → command line → docs.
5. **Run it.** Before saying "done", build the binary and run every new command with `--help`,
   with no configuration and with a minimal one. A server must say in its first lines what is on,
   what is off and why, and must refuse to run when it cannot do its job.
6. **Once per process** for schedulers, observers, transports, limiters and cool-downs; **count
   your goroutines** and wait for all of them; test stop and leak.
7. **Test with more than one** worker, user, channel and site whenever a setting or a table allows
   more than one.
8. **Exactly-once effects** need an owner check or fencing token at the moment of the effect.
9. **Structured logs** through an injected `log/slog` logger with a job ID; no direct writes to
   stderr outside `main`; no secret or message content in any log.
10. **A decision gets an ADR** in the same branch: state machines, schemas, protocols,
    dependencies, security boundaries.
11. **Files stay small**: over about 500 lines, split by concern; a package per bounded piece.
12. **Coverage never drops** in an existing package by more than two points; `internal/wire`
    counts; new packages ≥ 90 %.
13. **Security checklist before merge**: input size limits and timeouts; allowlist validation of
    identifiers before URLs, paths, SQL or arguments; escaping per sink; authorization on the
    object, deny by default; constant-time secret comparison; secrets only from the environment,
    `0600` files or the secret box and redacted everywhere; loopback by default; reasons on every
    lint suppression.
14. **Never** ask for, type, store or print the owner's keys, tokens or cookies; never upload to
    archive.org, deploy, publish or tag a release on your own; write owner steps instead.
15. **Stop and ask** when a task conflicts with `PLAN.md`, when a product decision is missing, or
    when a test can only pass by weakening a rule, a linter, a gate or a test.

The full protocol with checklists per area is in `docs/dev/prompt-engineering-protocol.md`; it
applies to every task from now on.
