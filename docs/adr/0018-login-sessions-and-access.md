# ADR-0018: Login sessions and who may see a video

- Status: Proposed. The owner decided on 2026-12-23 that his login is never a reason to refuse a video, and that
  closed videos are published only after a confirmation per channel; two defaults still
  [need his confirmation](#for-the-owner-to-confirm)
- Date: 2026-12-23
- Plan decisions: D15, D22, D25, D26, D27, D33. Refines ADR-0009; D24 (proxy pool) is not part of it.

## Context

Queued jobs refused every video whose availability was not exactly `public`, and all closed videos even with a
login. Most sites do not report an availability at all, so ordinary videos were refused. The owner decided on
2026-12-23 that a login he provides must be usable. At the same time, nothing that is behind a paywall may reach a
public archive by accident: an upload to archive.org cannot be undone in practice.

## Decision

**One policy.** `access.Decide(content, use, ruling)` is a pure function that archive, queue, bot, observer and live
recording share. Its answers are publish, keep private, wait for a session, and skip.

| Audience at capture | Without a fitting login | With one |
|---|---|---|
| not stated and shown without a login, public, unlisted | publish | publish |
| age limit 18 or more, `needs_auth` | wait | publish |
| members, premium, private: `skip` | skip | skip |
| the same: `keep-private` | wait | keep |
| the same: `publish`, confirmed | wait | publish |
| the same: `publish`, not confirmed | wait | keep |
| not stated, reached with a login, and no clear answer without one: `skip` | – | try again later |
| the same: `keep-private` | – | keep |

- A value that the program does not know counts as private. A missing value never opens what an earlier answer or
  attempt closed; only `public` and `unlisted` do. `needs_auth` does not, because niconico says so for videos that have to
  be paid for. The zero values permit nothing.
- **What the site does not say.** Most extractors of yt-dlp report no availability; for Twitch the refusal of a request
  without a login is the only sign that a recording is for subscribers. So the refusal is part of what is known about a
  video. It is stored with the job (`seen_audience`, `seen_age`) and holds for later attempts. When a request begins with
  a login (a retry, the hour after a bot check, a cookies file in `config.yaml`) and the site says nothing, the site is
  asked once more without it. The same video, not shorter, means that everybody can see it; it is then archived without
  the stored session. A refusal counts as such. Anything else is unclear and never published without a confirmation.
- **The same video needs a proof.** A page can show visitors a trailer and members the whole film, under one address and
  one ID, and for many pages yt-dlp tells no length. Then the media that it would download are compared
  (`likenessOf`): number, format, size, and the address without its query. Other media mean members-only; addresses that
  a site makes anew for every request prove nothing, and the video is unclear. A running stream has no length; there the
  ID of the site is enough, except on pages that yt-dlp does not know.
- **A trailer does not take the place of the film.** When the request without a login succeeds, the site says nothing, the
  user has a login marked `--member` for the site, and the choice for the channel wants members' videos, the site is asked
  once more with that login (`askMember`). If it gets another video, that one is archived by the rules for members-only
  videos. This costs one request per video, only for users who made that choice and only on sites that say nothing.
- **A login that is replaced keeps its marks.** One job asks for an age-verified account and another one for a member;
  whoever follows both hints must end up with a login that serves both. The command says which marks it kept.
- **Refusals are closed unless they are known to be open.** yt-dlp's stock phrase "only available for registered users" is
  used for free accounts, subscriptions, tickets and private groups alike. It counts as a plain login wall only for
  extractors where a free account is enough, according to their source (`freeAccountSites`), and so do a few exact texts.
  Every other text that asks for a login means `ErrAccountsOnly`, which is treated as members-only. The texts of
  yt-dlp 2026.12.12 are in `testdata/refusals.jsonl`, each sorted by hand.
- The downloaded metadata is judged again before anything is uploaded, also by `yt2aorg archive`, and its item name
  must still be the expected one. A live recording keeps the destination of
  its first answer, so a public stream stays public (D22).
- `publish` needs a recorded confirmation for exactly the channel that the site names, or for the single video: who,
  when, which interface, which channel, exact text. Rows cannot be changed or deleted, only withdrawn; the database
  enforces that. A watched playlist and the general choice never publish, as they may contain videos of others. Of the
  confirmation of a video and a choice against publishing its channel, the later one counts.
- A channel is what `channel_id` names. Twitch has none for recordings and streams, so the name in the address
  (`uploader_id`) takes its place there. It can change hands after a rename; the guide says so.

**Sessions.** They belong to one user, for one site, with the flags age-verified and member and an optional list of
channels. Only cookies of that site are kept. They are sealed with AES-256-GCM; the key lies outside the
database and is created with the first login. A `Guard.Visit` accompanies one video from the first request to the last:

- The first request is anonymous. A session is used only if the refusal is one that it can solve.
- A bot check is answered once per job with a session; the job remembers that. Then the site pauses as before. After a
  successful answer the site is visited with the session for an hour, instead of provoking a check for every video. The
  warning that users see before they save a login says so.
- A session that met a bot check or was refused rests for one hour, doubling up to a day. A job that needs it is queued
  for the end of the rest, without using up an attempt. Only a job that no session can help waits as `needs_session`,
  also when the only session was refused for this very video.
- A session that cannot be opened, because the secret key was replaced, is passed over; the job names the key if no other
  session helps.
- yt-dlp gets a `0600` copy in a `0700` directory. Its changes are merged into the stored cookies with a three-way
  comparison, so that two calls at a time do not undo each other. If the login cookies are gone, the session is
  marked as logged out and the stored ones stay. The directory of each copy holds a file that its process keeps locked. A
  free lock proves that the process is gone; such copies are deleted at every start, before a login is lent, and when one
  is removed.
- yt-dlp passes cookies to ffmpeg as an argument. HLS is therefore downloaded by yt-dlp itself when a login is used, and a
  download that yt-dlp announces to hand over is stopped. Between the announcement and the stop lie milliseconds.
- Jobs without a fitting session end as `needs_session` and are queued again by a new session of the same user.
  A link can have one waiting job for each user, as nobody can add a login for the job of somebody else. It has at most
  one job in all other unfinished states, as before.

**Private folder.** `privatestore` keeps the item in its final layout with a manifest and SHA-256 sums below the
data directory. It is a separate port with no path to the archive client; only `access.Kept.Publish` moves an item, and only
with a confirmation, and only after the files were compared with their sums. Jobs end as `skipped` with the kind
`kept_private`, so that no interface shows an archive.org link.
A live recording is noted there before its first second is recorded. If the state file of the recording is lost later,
this note decides, and not what the site says by then.

**Schema.** Versions 5 to 12 are those of the branch `feat/m3-access`, byte for byte, so that databases of either side
can be upgraded. Version 13 brings the new form. Before an upgrade the database is copied to `<name>.v<N>.bak`. The
copy is written under another name, checked and renamed, so that an interrupted start leaves no half copy. It always
holds the jobs of now: a different copy of an earlier try gets its time as a part of its name. The branch
stored whole exports; the logins of other websites are removed when a session is first used.

## For the owner to confirm

1. A login wall that the program does not know counts as closed. Such a video is skipped by default, although a free
   account might be enough for it.
2. With a cookies file in `config.yaml` or `--cookies`, a video whose site does not say who may see it is published
   only when it can also be seen without the cookies.

Both keep a paid video from being published by accident. The price is that some videos need a choice or a confirmation
first.

## Alternatives

- *One global `include_members_only`*: says nothing about permission and covers everybody's videos. The option is
  read and ignored.
- *Always send the login*: simpler, but ties every download to the account and makes a ban more likely.
- *Proxy pool together with the sessions*, as in the branch: sessions work without it. The table is kept; sessions that were
  bound to a proxy ask to be exported again, because the login is tied to that address.
- *Deleting old rows of unclear ownership silently*: they could never be used; the upgrade removes them, and the copy of the
  database still has them.

## Consequences

- Unlisted videos and videos of sites that report no availability are now archived by queued jobs.
- An administrator is trusted: the program records a confirmation, it cannot check that it is true.
- A session that the user marks wrongly costs one refused request and an hour of rest, not a publication.
- Videos behind a login wall that nobody here knows are skipped by default although a free account might be enough. The user
  can keep them, and publish them after a confirmation. The list of known sites has to be looked through with new versions
  of yt-dlp.
- With a cookies file in `config.yaml`, every video of a site that states no availability costs one more request. If that
  site answers no request without a login at all, its videos are not published without a confirmation.
- Whoever can read both the key and the database can open the logins. The key protects copies of the database, not a
  server that was taken over. Somebody who can write to the database could also assign a login to another user.
- Kept items need space until somebody decides.
- An older program cannot open a database of version 13.
