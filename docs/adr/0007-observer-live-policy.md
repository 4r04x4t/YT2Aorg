# ADR-0007: Channel observer, live recording, chat and restricted content

- Status: Accepted; [ADR-0018](0018-login-sessions-and-access.md) says how restricted content is handled, and
  [ADR-0019](0019-twitch.md) proposes to archive Twitch streams after their end
- Date: 2026-12-10
- Plan decisions: D16, D20, D21, D22, D23, D26, D27, D35

## Context

Videos and live-stream replays are often edited, restricted to members or deleted later. Chat is
lost with the replay. Some content is paywalled or age-gated.

## Decision

- Observer: YouTube RSS feeds, WebSub push when a public URL exists, yt-dlp listing as backfill
  and for other sites. Channels can be archived automatically on a schedule with daily limits.
- Live recording is a core feature: a running stream is recorded from 0:00 (`--live-from-start`),
  not from the moment it was detected, as long as the platform still serves the start; cut into segments with
  stream copy, each segment uploaded to the same item and deleted.
- Live chat is archived with what the public chat showed (author name, channel ID, badges, profile
  image) plus an offline replay viewer. No crawling of chatters' profile pages, no cross-stream
  database of people.
- Content public at capture time is uploaded and stays archived if it is restricted later.
- Members-only content is handled per channel: `skip` (default), `keep-private` (private storage),
  or `publish` only after an admin confirms ownership or the creator's permission.
- Age-restricted content needs an age-verified cookie session; jobs without one wait as
  `needs_session`.

## Consequences

- Any stream length fits a small disk.
- Paywalled content is never published silently.
- Recorder backends (yt-dlp, streamlink, ytarchive) sit behind a port and can be swapped.
