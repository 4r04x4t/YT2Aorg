# Watched channels

`yt2aorg serve` can poll channel feeds and create jobs without a manual archive command. A channel
always has an explicit Internet Archive collection.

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
```

Each command takes effect at once, also while the server is scanning the channel: the scan stops or
continues with the new settings, also for what a running request brings. A new schedule applies
immediately. Jobs that are already queued keep their settings and still run after a pause or removal;
`jobs cancel` stops them.

`channels list` also shows how many videos wait for a job under the current settings, how many
streams are scheduled, running or just ended, and how many videos are for members only or unavailable
(removed, private, blocked or age-restricted).

## What happens to a new video

Every video the feed or a listing names is first stored in the channel's ledger, so nothing depends on
the feed still listing it later. The observer then asks the site about each new video once, checks
archive.org and creates one job. Known videos cost no further request, apart from a few rare looks in
the first month that notice when a video was removed, restricted or released.

- **Members-only, private or removed**: recorded, not archived. It is looked at again after six hours
  and then less and less often for a month. If it becomes public, it is archived like a new upload,
  on a later day when the daily limit is used up.
- **Any other error**: the video stays open. The wait before the next attempt grows with its age, up
  to one day. Other videos are not held back.
- **Job finished, failed or cancelled**: that is final. A changed title or date does not create
  another job. Use `jobs retry`. When another bot user cancelled their own job for the same video, or it
  failed, the channel still creates one.

One scan asks about at most 25 videos of a channel. When more are waiting, as after `--backfill`, the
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
| ended, live job failed, was blocked or never started | Archives the finished video as an ordinary job. |
| ended, live job cancelled by you | Nothing; cancelling is final. |

If a failed recording has already uploaded a part, the finished video is not added to that item.

## Limits towards the site

All normal job caps, request rate limits and bot-check handling still apply. On a bot check, or when
the feed answers with HTTP 429, the observer stops and pauses all new requests to that site, downloads
included, for one hour. Each further bot check within a day of the last pause doubles it, up to 24
hours; a server restart starts again at one hour. Requests already in flight are not cancelled. The
backlog continues where it stopped.

A listing may take 15 minutes and a single video two minutes before the observer gives up and goes on
with the next one. A source without a feed whose listing takes too long is tried again after at least
an hour.

YouTube feed and backfill entries must contain valid video IDs; their watch URLs are reconstructed
rather than trusted from entries or probe metadata. Probe identities must match the observed video.
Feed redirects are restricted to the original origin.

Queued videos and live streams require explicit `public` availability; unlisted content and
sources that omit availability are blocked for manual review.

## Live recording

Live recording rejects video IDs that cannot safely form portable filenames, including path
separators and output-template characters; it does not rename them.
Percent signs in the work directory are treated literally by the recording output templates.

**Live recording is not yet reliable.** The recorder now refuses input without both video and
audio rather than publishing a single-stream recording. This also blocks genuinely audio-only or
video-only live streams, and does not repair previously saved segments or guarantee complete
audio throughout a recording. Separate formats, resume and resource-limit safeguards still need
end-to-end verification. Do not rely on live archives until these issues are fixed.

Only streams reported as `public` may be recorded or published. Subscriber-only and premium-only
streams are blocked even with `--include-members-only`; private, unlisted, `needs_auth`, missing
or unknown availability is also blocked. This conservative policy can block otherwise accessible
streams when the source does not report availability. Age-restricted streams require a cookie
file. Access is checked initially,
before publishing each new or pending segment, and before publishing live chat. An unavailable probe
or changed identity stops publication and retains pending segments. Access can still change between
checks or within a segment, so this is not a complete safeguard against publishing restricted content.

The intended behavior is to request the platform's
available beginning, stream-copy 45-minute segments, append each verified segment to one item and
delete it before exposing the next checkpoint. Resume behavior is not yet verified.
When waiting for a scheduled stream, yt-dlp checks its availability every 60 seconds.
Live dry runs only prepare metadata; they do not record, upload or recover segments. The queue
cannot yet store a dry-run plan, so a queued dry run finishes as blocked with that explanation.
On retry, saved but unuploaded segment files are verified and uploaded before recording resumes.
If other numbered segment files remain, recording stops without overwriting them; retain them for
manual inspection. This does not yet prevent repeated footage or prove gap-free resume.
Like ordinary archives, new live jobs block on an existing item without media unless
`--fill-incomplete` was requested; a job may still resume its own checkpointed segments.
The current recorder cannot verify whether capture started at the beginning or determine the first
captured timestamp. It omits those item metadata fields rather than guessing; existing job records
with `live_from_start: false` do not establish that the beginning was missed.

With `--chat messages`, the public chat of a live recording is stored as `<id>.live_chat.json` and rendered to a
self-contained `<id>.live_chat.html`. `--chat messages+avatars` additionally saves one bounded image
per author in `<id>.chat_avatars.zip`. No profile pages are visited and no cross-stream people
database is maintained.

## Telegram

Users of the bot can run `/channels list`, `add`, `pause`, `resume`, `remove` and `set`:

```text
/channels add https://www.youtube.com/@example my_collection interval=30m delay=6h
/channels add https://www.youtube.com/@example my_collection cron=0 * * * *
/channels set <channel-id> max-videos=20 quiet=22:00-06:00
```

The same ownership rules as `/job` apply: administrators can manage every channel, while users can
manage only channels they added. Nobody can take over a watched channel by adding it again.

`/channels add` follows the rules for ordinary links. Private network addresses are refused, other
sites are for administrators unless `telegram.allow_generic_urls` is on, and lookups share the limit
`telegram.max_concurrent_resolves`. Finding the ID behind a handle may take ten times
`telegram.resolve_timeout`. Only one such search runs at a time, so that links are still answered; when
`max_concurrent_resolves` is 1, it gets no more time than a link. A `/channel/UC…` address needs no
search. Users can have a channel checked every five minutes at most, by interval or cron;
administrators may choose any schedule.
