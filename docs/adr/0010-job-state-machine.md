# ADR-0010: Durable job states and renewable leases

- Status: Accepted
- Date: 2026-12-10
- Amended: 2026-12-23 (leases, waiting jobs, server problems)
- Plan decisions: D18, D29, D31, D33

## Context

A server process may stop during download, upload or verification. At the same time, several workers
must not claim or mutate the same job, and a late worker must not overwrite cancellation or a newer
lease.

## Decision

- `queued` is the only runnable waiting state. A positive `not_before` delays it until the retry
  deadline. Enqueue deduplicates unfinished work by URL. When a request states another kind than the
  queued or blocked job of the same URL, that job is converted, unless it is a live job with recorded
  segments: nothing else uploads those. A request also moves a waiting live job to an earlier time.
- `Lease` atomically changes a runnable or expired job to `leased`, increments `attempts`, records a
  unique worker owner and lease expiry, and returns the complete snapshot. The caller names the kinds
  of job it accepts and the jobs that still run in its process, which it must not get a second time.
  Progress may then move through `downloading`, `uploading` and `verifying`.
- `Update`, `Heartbeat`, `Fail` and `Complete` require the current owner. An expired lease stays valid
  for its owner until another worker takes the job over, so a machine that slept keeps its job. An
  update without that ownership is a `job lease lost`, not a retryable success.
- `Complete` accepts only the terminal states `done`, `skipped`, `blocked`, `needs_session`
  ([ADR-0018](0018-login-sessions-and-access.md)) and `cancelled`. `Fail`
  with a retry deadline releases the job to `queued`; without a deadline it becomes terminal
  `failed`.
- Expired active leases are reclaimable by the next atomic `Lease`. Cancellation clears the owner,
  so a stale worker cannot upload or persist progress after cancellation.
- The dispatcher owns retry policy and exponential backoff. A lease above the configured attempt
  cap becomes terminal `failed` before the runner is called; a deferral or graceful shutdown release
  decrements the lease count and does not consume an attempt. A run that made durable progress, such as
  an uploaded live segment, starts the count again, also when it is killed afterwards. A live job that is cut
  off every time gets twice as many attempts. Explicit retry starts with a fresh budget. CLI
  retry restores a terminal job; the bot additionally refuses to retry `done` or `skipped`.
- Waits for a stream do not count as attempts. The job keeps the error kind of its wait and measures
  the time limit from `started_at`; a network error, a bot check or a restart in between does not start
  the limit again. A problem of the server (next point) replaces that kind and does start it again:
  nobody looked at the stream meanwhile, and the user has to read what must be repaired.
- Some problems belong to the server and not to a video: archive.org rejects the access keys, the
  configured cookies file cannot be used, or not even `reserve` is free on the disk. The job that meets
  one goes back to its place in the queue without using up an attempt, and `app.QueueHold`, shared by all workers of the process, stops the
  leasing of further video jobs. After 15 minutes (keys) or one minute (cookies file, disk) one worker
  tries one job. While the disk is full, that try asks nobody, neither the site nor archive.org. A video that
  starts to download ends the hold for the cookies file and the disk. Only an
  accepted upload ends it for the keys, because archive.org can accept keys when it is asked and
  refuse them for an upload; after two such refusals in a row nothing more is downloaded until there are
  new keys. The web interface puts new keys into use at once, also those that `yt2aorg setup` has stored
  ([ADR-0015](0015-web-interface.md)); without it the server has to be restarted. The problem is logged once,
  and only the user of that job gets a message. The hold is not stored: a restart ends it. Live jobs are leased during a
  hold, because a stream that is not recorded now is lost. So are, while the disk is full, the jobs whose video is
  on it already (ADR-0019): nothing else would make room again.
- A spam verdict of archive.org holds all uploads, because every further one can make it worse. Unlike the hold above it
  is stored (`refused_uploads.holds`, or the blocked job), so a restart keeps it, and commands on the same data respect
  it. No video job starts, and one that was already running waits as `uploads_held` without using up an attempt. Streams
  are recorded, and their segments wait on the disk ([ADR-0013](0013-live-recording-pipeline.md)). Only the owner lifts
  it, with a retry or cancel of the job or the item.
- A refused collection concerns the videos for this collection only. The job that meets the refusal is blocked, and the
  others wait before anything is downloaded (`QueueHold.enterCollection`): a mistyped name must not cost the download of
  a whole channel. One of them tries again after 6 hours. They also go on when the server starts, when the keys are new,
  or when a video got through. `jobs change-collection` and `channels set --collection` move the jobs of which archive.org
  holds nothing. A single refusal after a video got through says something about that video and holds nobody.
- A video that does not fit the disk although the reserve is free is blocked at once: another attempt would
  only read its page again. If it would fit without the finished downloads of other jobs, it waits ten minutes
  instead. A live job is tried again, because its uploads make room.
- `Prune` deletes ended jobs after `server.retention`, but never a blocked one or one that waits for a login, because
  both wait for the user, and never one with footage that is not uploaded.
- A job that goes back to the queue for a minute or more updates its message in the chat with the
  reason and the time.

- A bot check pauses the whole site for all jobs. Its users are told once per chat, not once per job, and
  once more when the first video gets past the check; the time alone proves nothing.
- A queued job has a reason to wait, so it cannot be retried. The data cap and a refused collection are the exceptions,
  because the user can do something about them: `retry` lets the job check it again, and a server that starts with room in the cap
  does that for the oldest jobs that fit.

## Consequences

- A process crash leaves no permanently leased job; the next worker can recover it.
- Lease ownership prevents late progress and terminal updates, while unfinished-URL uniqueness and
  the Internet Archive pre-upload lookup prevent duplicate durable outcomes after recovery.
- Attempts expose the current retry budget. Bot-check/data-cap deferrals retain the job, and
  explicit operator retry starts a new bounded series.

