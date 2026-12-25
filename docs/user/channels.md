# Watched channels

`yt2aorg serve` can poll channel feeds and create jobs without a manual archive command. A channel
always has an explicit Internet Archive collection
([which one?](getting-started.md#choosing-a-collection)).

## Add a channel

```bash
yt2aorg channels add https://www.youtube.com/@example \
  --collection my_collection \
  --sections videos,shorts,streams \
  --interval 15m \
  --delay 6h \
  --max-videos 20 \
  --backfill
```

Handles, legacy channel names and permanent `UC…` URLs are stored by permanent channel ID, so a
renamed handle keeps working. The ID is taken from the channel's own uploads. For a very large
channel this can take minutes; its `https://www.youtube.com/channel/UC…` address needs no lookup.
Other yt-dlp sources use a stable hash of their canonical URL.

Twitch channels have sections of their own and are checked in another way, see
[Twitch](twitch.md#watch-a-channel). What this page says about feeds, sections and `--backfill` is about
YouTube.

A link to one section, such as `https://www.youtube.com/@example/streams`, selects only that section.
Otherwise the default sections are Videos, Shorts and Live.

Adding a channel that is already watched changes nothing and says so. Use `channels set` to change
its settings.

| Option | Meaning |
|---|---|
| `--sections videos,streams` | Only these sections are archived; see below |
| `--interval 15m` | Periodic scan interval |
| `--cron '*/15 9-17 * * 1-5'` | Five-field cron in the server's time zone; replaces `--interval` |
| `--delay 6h` | Earliest start of a video job after publication; streams never wait |
| `--quiet 22:00-06:00` | Pause new site requests in local time |
| `--max-videos 20` | New jobs per day; `0` is unlimited |
| `--max-bytes 50GiB` | Download-plus-upload estimate limit per day; `0` is unlimited |
| `--backfill` | Also archive the older videos of the selected sections |
| `--chat messages` | Chat of streams, live and as a replay: `off`, `messages` or `messages+avatars` |
| `--comments top` | Comments of ordinary videos: `off`, `top` or `all`; also `--comments-limit` and `--comments-max-size` |
| `--auto=false` | Store the source without automatic archiving |

Quiet hours include the start time and end just before the configured end time; an overnight
window such as `22:00-06:00` permits scans during the day. Quiet hours follow the local wall
clock across daylight-saving transitions, including skipped or repeated hours. A scan that is
running when they begin stops and continues afterwards.

### Sections

Videos, Shorts and Live are recognised in the channel's feed. A premiere counts as a video, which
shows only after it has ended. Playlists, Podcasts, Releases, Courses and Posts never appear in the
feed; they are listed once a day instead. Without `--backfill`, what such a section already holds
when it is first listed is not archived. A section the channel does not have is empty, not an error.

`channels set <channel-id> --backfill=false` stops a backfill: older videos without a job stay in the
ledger, cost no requests and are not archived, while new uploads go on as before. The same happens to
the listed videos of a section that you no longer select. Turn the option or the section on again and
they continue where they stopped.

### Daily limits

Only new jobs count; a running stream or a job that already exists does not count again. Videos over
the limit are kept and get their turn on the following days, even after they have left the feed.

Daily byte counts are estimates, not measured network usage, so this setting alone is not a hard
data cap. The size of a video is known only after a request. When three videos in one check are larger
than what is left of the day's bytes, the limit counts as used up and the observer asks about no more
waiting videos until the next day, when the oldest ones come first. A video that is larger than a
whole day's limit, or has no size estimate, cannot be archived under the limit. It is reported in the
server log and looked at again about once a week; raising or removing the limit gives it a new chance at
the next check.

The size of a stream is not known in advance: **with `--max-bytes`, streams are not recorded live.**
Their video is archived when the stream has ended. Leave `--max-bytes` out to record streams, and use
`data_cap` for a hard limit.

Without `--chat` or `--comments`, the channel follows the server's `config.yaml`. Channels that were added
before this was possible keep their chat setting, normally `off`. See
[Comments and chat replays](comments-and-chat.md).

## Manage

```bash
yt2aorg channels list
yt2aorg channels pause <channel-id>
yt2aorg channels resume <channel-id>
yt2aorg channels remove <channel-id>
yt2aorg channels set <channel-id> --interval 1h --delay 12h
yt2aorg channels set <channel-id> --members-only keep-private
```

`--members-only` decides about videos for members, premium and private videos, see
[Videos that need a login](login-sessions.md#members-only-premium-and-private-videos).

Each command takes effect at once, also while the server is scanning the channel: the scan stops or
continues with the new settings, also for what a running request brings. A new schedule applies
immediately. Jobs that are already queued keep their settings and still run after a pause or removal;
`jobs cancel` stops them. A new `--collection` is the exception: it also applies to the jobs of this channel that wait or
that archive.org has refused, as long as archive.org holds nothing of their video. The refused ones run again.

`channels list` also shows how many videos wait for a job under the current settings, how many
streams are scheduled, running or just ended, and how many videos are for members only or unavailable
(removed, private, blocked or age-restricted). It says how many of the waiting videos are larger than the
whole daily limit, and for a [Twitch channel](twitch.md#watch-a-channel) also when Twitch deletes the next
broadcast and whether the last checks failed.

## What happens to a new video

Every video the feed or a listing names is first stored in the channel's ledger, so nothing depends on
the feed still listing it later. The observer then looks for the waiting videos on archive.org, 100 at once.
Those that are there are done: they need no job, no request to the site and no place in the daily limit. It
asks the site about each of the others once and creates one job. Known videos cost no further request, apart
from a few rare looks in the first month that notice when a video was removed, restricted or released.

- **Removed, or not open to you**: recorded, not archived. It is looked at again after six hours and then
  less and less often for a month. If it becomes reachable, it is archived like a new upload, on a later
  day when the daily limit is used up. Videos of the last month are also looked at again when the channel's
  owner adds a login or an administrator changes the choice for members-only videos, see
  [Videos that need a login](login-sessions.md).
- **Any other error**: the video stays open. The wait before the next attempt grows with its age, up
  to one day. Other videos are not held back.
- **Job finished, failed or cancelled**: that is final. A changed title or date does not create
  another job. Use `jobs retry`. When another bot user cancelled their own job for the same video, or it
  failed, the channel still creates one.

One scan asks the site about at most 25 videos of a channel, with the pause of `rate_limit.sleep_min` to
`sleep_max` between them, and for half an hour at most. When more are waiting, as after `--backfill`, the
next scan follows within 15 minutes, whatever the interval, until the backlog is done. Use quiet hours
to keep times of day free of requests. A finished backfill is listed again once a week, which also
finds uploads that the 15-entry feed missed during a long outage.

A check that was cut off does not wait for the next regular time, which matters for channels that are
checked once a day: it is repeated right after a server restart, within 15 minutes after a crash, when
the pause after a bot check ends, and within an hour when the feed could not be read.

### Streams

| The stream is | What the observer does |
|---|---|
| scheduled | Creates a live job that starts two minutes before the announced time. A changed time moves the job. |
| running | Creates a live job at once. `--delay` does not apply. |
| just ended, video not ready | Waits and looks again about every hour. |
| ended, recording archived | Nothing more; the recording is the archived item. |
| ended, live job failed after it had archived a part | Tries that job once more: it takes the rest from the finished video. |
| ended, live job failed without any part, was blocked or never started | Archives the finished video as an ordinary job. |
| ended, live job cancelled by you | Nothing; cancelling is final. |

When a recording fails again after the stream is over, its message says so, and its item keeps the part that it
has. `yt2aorg jobs retry <id>` or the bot's **Retry** button tries again. The finished video as a whole is never
added to such an item.

## Limits towards the site

All normal job caps, request rate limits and bot-check handling still apply. On a bot check, or when
the feed answers with HTTP 429, the observer stops and pauses all new requests to that site, downloads
included, for one hour, or five minutes for Twitch. Each further bot check within a day of the last pause
doubles it, up to 24 hours; a server restart starts again with the first pause. A bot check that a job meets
pauses the site for up to twice as long. Requests already in flight are not cancelled. The
backlog continues where it stopped.

A listing may take 15 minutes and a single video two minutes before the observer gives up and goes on
with the next one. A source without a feed whose listing takes too long is tried again after at least
an hour.

YouTube feed and backfill entries must contain valid video IDs; their watch URLs are reconstructed
rather than trusted from entries or probe metadata. Probe identities must match the observed video.
Feed redirects are restricted to the original origin.

Which videos and streams are archived, and what is needed for the others, is described in
[Videos that need a login](login-sessions.md).

## Live recording

Live recording rejects video IDs that cannot safely form portable filenames, including path
separators and output-template characters; it does not rename them.
Percent signs in the work directory are treated literally by the recording output templates.

Live recording is **experimental**: it has been tested with simulated streams only, not yet on real sites. A stream is
recorded from its beginning when the site still has it, in segments of 45 minutes with the original
video and audio. After an interruption the recording continues about 10 seconds before the point where
it stopped, so a little footage repeats. When the stream ended in the meantime, the rest is taken from
the finished video. If something may be missing, the item does not claim to be complete. YT2Aorg needs
room for about three segments. A stream that cannot be paused, such as one of Twitch that Twitch does not
keep, is recorded on while segments wait for a slow upload, and can take all the space down to `reserve`,
or up to `max_work`. How it works is described in
[ADR-0013](../adr/0013-live-recording-pipeline.md).

The same rules as for videos apply to streams: open ones are recorded, age-restricted ones and those behind a
login need a login, members-only ones follow the choice for the channel, see
[Videos that need a login](login-sessions.md). Whether a recording is published or kept on the server is decided when it
begins; what happens when a stream closes to the public later is in the table below. Twitch is an exception: its streams are recorded without a login, so a stream for subscribers is never recorded.

Each finished segment is uploaded to one item, checked and then deleted from disk. If archive.org does
not answer, the step is repeated for more than an hour; after that the segment waits on disk and the
recording goes on. It also goes on when archive.org rejects the server's keys or the collection: the
footage waits on disk until that is repaired. The site is asked about access once per segment:

| The site says | What happens |
|---|---|
| public | The segment is published. |
| the running stream is no longer public | The recording stops. Unpublished segments stay on disk and the job is blocked. |
| deleted, private or members only, and the stream has ended | Everything recorded so far was public and is published, with the chat. |

Access can be checked only between segments. If a stream closes to the public and ends within the same
segment, that segment is published.

A live job writes only to an item it created itself, to an item without media if `--fill-incomplete`
was requested, or to one that you declared yours with `yt2aorg jobs retry --item-is-mine <job-id>`. If
somebody else archives the stream first, the job is blocked and the recording stays in the work
directory. An interrupted recording is continued by the next attempt, and a stream that was recorded
completely is never recorded again. `live_from_start` and `first_captured_at` are added to the item only
when the recorder proved them.

At the end the item also gets `<id>.info.json`, `<id>.description` and the thumbnail, like every other item,
with the title and the length that the stream has then. If the video has been deleted or closed by that time,
the last public state is used. The title of the item itself stays the one from the start of the recording.

After the queue has stored that the job is done, its work directory is removed. If a recorded file could not be archived, the
directory is kept and the server log names the file. The directory of a job that you cancelled is kept
too; it has the name of the job, and you can delete it when you no longer need the footage.

Live dry runs only prepare metadata; they do not record, upload or recover segments. The queue cannot
yet store a dry-run plan, so a queued dry run finishes as blocked with that explanation.

With `--chat messages`, the public chat of a live recording is stored as `<id>.live_chat.json` and rendered to a
self-contained `<id>.live_chat.html`. `--chat messages+avatars` additionally saves one bounded image
per author in `<id>.chat_avatars.zip`. No profile pages are visited and no cross-stream people
database is maintained. Times count from the start of the stream when the site tells it. If the chat
cannot be read, it is archived without the replay page.

## Telegram

Users of the bot can run `/channels list`, `add`, `pause`, `resume`, `remove` and `set`:

```text
/channels add https://www.youtube.com/@example my_collection interval=30m delay=6h
/channels add https://www.youtube.com/@example my_collection cron=0 * * * *
/channels set <channel-id> max-videos=20 quiet=22:00-06:00
```

Without `backfill=true` only new videos are archived, and the answer to `/channels add` says so.

The same ownership rules as `/job` apply: administrators can manage every channel, while users can
manage only channels they added. Nobody can take over a watched channel by adding it again.

`/channels add` follows the rules for ordinary links. Private network addresses are refused, other
sites are for administrators unless `telegram.allow_generic_urls` is on, and lookups share the limit
`telegram.max_concurrent_resolves`. Finding the ID behind a handle may take ten times
`telegram.resolve_timeout`. Only one such search runs at a time, so that links are still answered; when
`max_concurrent_resolves` is 1, it gets no more time than a link. A `/channel/UC…` address needs no
search. Users can have a channel checked every five minutes at most, by interval or cron;
administrators may choose any schedule.
