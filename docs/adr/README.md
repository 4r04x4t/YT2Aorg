# Architecture decision records

Each record explains one decision: its context, the decision, and the consequences. The plan
([PLAN.md](../../PLAN.md)) lists the decisions as D1–D38; the records group them by topic.

To change a decision, add a new record that supersedes the old one and note it in the status of the old one; do not
rewrite history. What the program already does although the owner has not confirmed it yet is *Proposed*; the record lists
the open points under "For the owner to confirm".

| ADR | Title | Status |
|---|---|---|
| [0001](0001-go-first.md) | Go first; other languages only where a platform requires them | Accepted |
| [0002](0002-hexagonal-two-tracks.md) | Hexagonal architecture and two deployment tracks on one core | Accepted |
| [0003](0003-media-handling.md) | External tools, original quality, disk mode | Accepted |
| [0004](0004-internet-archive-format.md) | Native Internet Archive client, tubeup-compatible items | Accepted, one point superseded by 0016 |
| [0005](0005-interfaces.md) | Telegram bot, web dashboard, auth and languages | Accepted, changed by 0015 |
| [0006](0006-workers-and-hosting.md) | Pluggable workers, job store and hosting providers | Accepted, one point to be replaced by 0020 |
| [0007](0007-observer-live-policy.md) | Channel observer, live recording, chat and restricted content | Accepted, changed by 0018 |
| [0008](0008-security-license-release.md) | Secrets, license, changelog and releases | Accepted |
| [0009](0009-proxies-and-cookie-sessions.md) | Proxy pool and cookie sessions | Accepted, partly built (0018); 0023 replaces the proxy pool |
| [0010](0010-job-state-machine.md) | Durable job states and renewable leases | Accepted |
| [0011](0011-sqlite-job-store.md) | Private SQLite job-store schema and migrations | Accepted, changed by 0018 |
| [0012](0012-telegram-authorization.md) | Telegram allowlist, roles and private-chat boundary | Accepted, changed by 0015 |
| [0013](0013-live-recording-pipeline.md) | Live recording pipeline, its state file and resume | Accepted |
| [0014](0014-interrupted-upload-recovery.md) | Finishing interrupted uploads: the journal, proof of ownership and `--item-is-mine` | Accepted |
| [0015](0015-web-interface.md) | Web interface: one-time links, files instead of tables, setup mode | Accepted |
| [0016](0016-comments-and-chat-replays.md) | Comments and chat replays next to a video | Accepted, one point superseded by 0022 |
| [0017](0017-public-access.md) | Who may see a video, and what is archived because of it | **Superseded** by 0018 |
| [0018](0018-login-sessions-and-access.md) | Login sessions and who may see a video | **Proposed**, the owner has to confirm points |
| [0019](0019-twitch.md) | Twitch: past broadcasts, streams and chat | **Proposed**, the owner has to confirm points |
| [0020](0020-google-colab.md) | Google Colab as a notebook for small lists; `jobs run` with a copy of the queue | **Proposed**, the owner has to confirm points |
| [0021](0021-work-directory-leftovers.md) | Files of a killed run are recognized by a free lock | Accepted |
| [0022](0022-archive-first.md) | Archive.org is asked before the video's site; one look at a page per run | Accepted |
| [0023](0023-network-routes.md) | Network routes for downloads: proxies, WireGuard, OpenVPN, free proxies | **Proposed**, proxies and WireGuard built, OpenVPN and free proxies not; the owner has to confirm points |

## Template

```markdown
# ADR-NNNN: Title

- Status: Proposed | Accepted | Superseded by ADR-NNNN
- Date: YYYY-MM-DD

## Context

## Decision

## Consequences
```
