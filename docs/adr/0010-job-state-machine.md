# ADR-0010: Durable job states and renewable leases

- Status: Accepted
- Date: 2026-12-10
- Plan decisions: D18, D29, D31, D33

## Context

A server process may stop during download, upload or verification. At the same time, several workers
must not claim or mutate the same job, and a late worker must not overwrite cancellation or a newer
lease.

## Decision

- `queued` is the only runnable waiting state. A positive `not_before` delays it until the retry
  deadline. Enqueue deduplicates unfinished work by URL.
- `Lease` atomically changes a runnable or expired job to `leased`, increments `attempts`, records a
  unique worker owner and lease expiry, and returns the complete snapshot. Progress may then move
  through `downloading`, `uploading` and `verifying`.
- `Update`, `Heartbeat`, `Fail` and `Complete` require the current owner and an unexpired lease.
  An update without that ownership is a `job lease lost`, not a retryable success.
- `Complete` accepts `done`, `skipped`, `blocked`, `cancelled`, and the parked `needs_session`
  state. The latter remains unfinished for URL deduplication and is not pruned; it can be retried
  or cancelled. `Fail` with a retry deadline releases the job to `queued`; without a deadline it
  becomes terminal `failed`.
- Expired active leases are reclaimable by the next atomic `Lease`. Cancellation clears the owner,
  so a stale worker cannot upload or persist progress after cancellation.
- The dispatcher owns retry policy and exponential backoff. A lease above the configured attempt
  cap becomes terminal `failed` before the runner is called; a deferral or graceful shutdown release
  decrements the lease count and does not consume an attempt. Explicit retry starts with a fresh
  budget. CLI retry restores a terminal job; the bot additionally refuses to retry `done` or
  `skipped`.

## Consequences

- A process crash leaves no permanently leased job; the next worker can recover it.
- Lease ownership prevents late progress and terminal updates, while unfinished-URL uniqueness and
  the Internet Archive pre-upload lookup prevent duplicate durable outcomes after recovery.
- Attempts expose the current retry budget. Bot-check/data-cap deferrals retain the job, and
  explicit operator retry starts a new bounded series.

