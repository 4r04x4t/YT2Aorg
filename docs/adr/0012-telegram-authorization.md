# ADR-0012: Telegram allowlist, roles and private-chat boundary

- Status: Accepted; changed by [ADR-0015](0015-web-interface.md) (sessions of the web interface)
- Date: 2026-12-10
- Plan decisions: D20, D27, D33, D34

## Context

The bot can enqueue uploads, inspect queue state and receive completion links. Telegram groups would
expose those operations and archive destinations to people outside the allowlist.

## Decision

- The operator configures the complete user allowlist and at least one administrator before the bot
  starts. There is no unauthenticated first-user bootstrap and no promotion by chat message.
- Roles are `admin` and `user`. Users can inspect, cancel and retry only jobs they own. Administrators
  can inspect global queues, readiness diagnostics and configured users.
- The bot accepts only private chats whose chat ID equals the sender ID. Group, supergroup, channel,
  mismatched private-chat and edited-message updates are ignored before application handling.
- Callback previews are owned by their creator. Expired previews, pending collection prompts and
  progress throttles are pruned; queue, preview, entry, resolver and timeout limits apply per local
  process.
- The bot token comes from the environment or an owner-only file. Generic user-submitted sites are
  administrator-only unless explicitly enabled and are checked for public DNS/redirect/dial targets.
- Logs contain error types, job IDs, states, site hosts and media identifiers only. Message text,
  titles, tokens, proxy credentials, cookie paths, signed URLs and webhook payloads are not logged.
  Errors of a job are logged by type only; `yt2aorg jobs show` has their text. Some messages are logged
  with their text, because nothing else would show them: errors of the job store, errors of a channel
  check, whose addresses belong to public channels and videos, warnings of a live recording, and what
  yt-dlp left out. In the last two every web address is shortened to its host, because the rest can name
  a person, such as the photo of a chat user, or carry a signature.

## Consequences

- A leaked group invitation does not grant queue or data visibility, and an allowlisted person
  cannot take over another user's job through a chat command.
- Revoking access requires changing the local allowlist and restarting the server. There is no
  external identity provider or shared-session model in M1.
- Administrators are deliberately more capable because they are responsible for readiness, generic
  sites and global queue inspection; all administrative replies still use localized, size-bounded
  Telegram formatting.

