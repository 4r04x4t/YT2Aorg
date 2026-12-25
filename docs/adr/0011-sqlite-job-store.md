# ADR-0011: Private SQLite job-store schema and migrations

- Status: Accepted; changed by [ADR-0018](0018-login-sessions-and-access.md) (database version 13, a copy before
  every change of the format, encrypted logins, one waiting job per user and link)
- Date: 2026-12-10
- Plan decisions: D18, D29, D31

## Context

The server needs a restart-safe queue without an external database service. Jobs contain a long-lived
state machine, lease metadata, Telegram ownership and retry-safe archive options.

## Decision

- The queue uses one SQLite database below the configured data directory. Its `jobs` table stores
  identity, canonical URL, durable options JSON, state, attempt and retry data, lease ownership,
  archive result identifiers, error classification, Telegram ownership/message IDs and UTC
  timestamps.
- A partial unique index forbids two unfinished rows for the same URL. Runnable, user and chat
  indexes support dispatch and filtered command pages. A `site_cooldowns` table persists normalized
  host pauses across process restarts.
- Database paths and their parent directories are owner-only on supported systems. SQLite runs
  through one local connection with an embedded migration rather than an external service.
- `PRAGMA user_version` is the schema version. Migrations run in an explicit transaction; a database
  newer than the binary understands is rejected without modification.
- Every version writes `options` by durable serialization. Proxy credentials and cookie-file paths
  are deliberately omitted and are injected from current local configuration only at run time.
- Timestamps are stored as UTC text; scheduling comparisons use SQLite Julian time to avoid
  fractional-string ordering mistakes.
- Terminal history is pruned at queue open after the configured retention period. Active jobs are
  never pruned.

## Consequences

- A queue can be copied, inspected and backed up as one file without a database daemon.
- Schema evolution is explicit and forward-safe. A new binary must contain every migration required
  between the stored version and the current version.
- Machine-local secrets never become part of queue backups or replicas. Intent fields such as stream
  mode, collection and retry timing remain immutable durable snapshots until an authorized command
  changes them.

