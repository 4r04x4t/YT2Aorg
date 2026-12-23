# Architecture decision records

Each record explains one decision: its context, the decision, and the consequences. The plan
([PLAN.md](../../PLAN.md)) lists the decisions as D1–D38; the records group them by topic.

To change a decision, add a new record that supersedes the old one; do not rewrite history.

| ADR | Title |
|---|---|
| [0001](0001-go-first.md) | Go first; other languages only where a platform requires them |
| [0002](0002-hexagonal-two-tracks.md) | Hexagonal architecture and two deployment tracks on one core |
| [0003](0003-media-handling.md) | External tools, original quality, disk mode |
| [0004](0004-internet-archive-format.md) | Native Internet Archive client, tubeup-compatible items |
| [0005](0005-interfaces.md) | Telegram bot, web dashboard, auth and languages |
| [0006](0006-workers-and-hosting.md) | Pluggable workers, job store and hosting providers |
| [0007](0007-observer-live-policy.md) | Channel observer, live recording, chat and restricted content |
| [0008](0008-security-license-release.md) | Secrets, license, changelog and releases |
| [0009](0009-proxies-and-cookie-sessions.md) | Proxy pool and cookie sessions |
| [0010](0010-job-state-machine.md) | Durable job states and renewable leases |
| [0011](0011-sqlite-job-store.md) | Private SQLite job-store schema and migrations |
| [0012](0012-telegram-authorization.md) | Telegram allowlist, roles and private-chat boundary |
| [0013](0013-live-recording-pipeline.md) | Live recording pipeline, its state file and resume |

## Template

```markdown
# ADR-NNNN: Title

- Status: Proposed | Accepted | Superseded by ADR-NNNN
- Date: YYYY-MM-DD

## Context

## Decision

## Consequences
```
