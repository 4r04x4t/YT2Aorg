# ADR-0017: Who may see a video, and what is archived because of it

- Status: Superseded by [ADR-0018](0018-login-sessions-and-access.md)
- Date: 2026-12-23
- Plan decisions: D8, D22, D26, D27. Refines [ADR-0007](0007-observer-live-policy.md)

## Context

yt-dlp reports in `availability` who may see a video. Only a few of its extractors do that, YouTube
above all. For Vimeo, Twitch, Bilibili, Dailymotion, every direct link and most of the other sites the
value is missing.

`yt2aorg archive` accepted such a video, but a queued job, and so the bot and watched channels,
archived only what was reported as `public`. Everything else was blocked for good as
`access_unverified`. The queue therefore refused most sites that yt-dlp supports, and it refused
unlisted videos and everything that needed the login that the user had set up on purpose.

The owner decided on 2026-12-23 that a video from any supported site is archived in the same way, and
that using his own login is never a reason to refuse a video. Paid and private content is still not
published automatically (D22, D26).

## Decision

One function, `checkAccessPolicy`, decides for direct runs, queued jobs, the bot's preview and live
recordings. "Login" means that a cookies file is configured (`cookies` in `config.yaml` or
`--cookies`).

| What the site says | Without a login | With a login |
|---|---|---|
| nothing | archived | archived |
| `public` | archived | archived |
| `unlisted` | archived | archived |
| `needs_auth` | blocked (`age_restricted`) | archived |
| age limit of 18 or more, together with one of the values above | blocked (`age_restricted`) | archived |
| `subscriber_only`, `premium_only` | not archived (`members_only`) | not archived (`members_only`) |
| `private` | blocked (`access_unverified`) | blocked (`access_unverified`) |
| any other value | blocked (`access_unverified`) | blocked (`access_unverified`) |

- A missing value counts as open. Whoever may not watch a video gets an error from the site and not
  its metadata, and yt-dlp turns that error into `members_only`, `age_restricted` or `unavailable`.
- A value that the program does not know counts as closed, because it was added to say something.
- `yt2aorg archive --include-members-only` stays the user's own decision for one run. It opens
  `subscriber_only` and `premium_only`, nothing else, and never for a queued job or a live stream.
- Every run applies the rule twice: to the metadata before the download, and to the metadata that came
  with it. In most cases that is the same document ([ADR-0022](0022-archive-first.md)); it is a newer one
  when the download had to read the page again. The second look also compares the item name, because the link
  may lead to another video by then. What was published cannot be taken back, so `yt2aorg archive` has no
  exception.
- For live streams "public" in the rules about captured footage means "open by this table".
- A watched channel queues a `needs_auth` video when the server has a login, and otherwise records it as
  restricted and looks again later.
- The bot warns before a video is queued when this table refuses it.

## Consequences

- The queue, the bot and watched channels work with every site that yt-dlp supports.
- An unlisted video is published when somebody who has its link asks for that. The link is the only
  thing that protects such a video, and the item makes it known.
- With the login of a member, a site that does not report `availability` could deliver a paid video
  without saying so. The program cannot tell, so a user who adds such a site with a login decides
  about it. YouTube reports its members-only videos.
- Publishing members-only and private videos after a recorded confirmation per channel, and keeping
  them privately, comes with the access-management milestone. It extends the last three lines of the
  table and does not change the others.
