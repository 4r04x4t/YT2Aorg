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
  --max-bytes 50GiB \
  --backfill
```

Handles, legacy channel names and permanent `UC…` URLs are stored by permanent channel ID, so a
renamed handle keeps working. Other yt-dlp sources use a stable hash of their canonical URL. The
default sections are Videos, Shorts and Live.

| Option | Meaning |
|---|---|
| `--interval 15m` | Periodic scan interval |
| `--cron '*/15 9-17 * * 1-5'` | Five-field cron; replaces `--interval` |
| `--delay 6h` | Earliest queue time after publication |
| `--quiet 22:00-06:00` | Pause new site requests in local time |
| `--max-videos 20` | Daily video limit; `0` is unlimited |
| `--max-bytes 50GiB` | Download-plus-upload estimate limit; `0` is unlimited |
| `--backfill` | Scan selected `--flat-playlist` sections for older videos |
| `--chat off` | Live-chat mode: `off`, `messages` or `messages+avatars` |
| `--auto=false` | Store the source without automatic archiving |

Quiet hours include the start time and end just before the configured end time; an overnight
window such as `22:00-06:00` permits scans during the day. Quiet hours follow the local wall
clock across daylight-saving transitions, including skipped or repeated hours.

Daily byte counts are estimates, not measured network usage, so this setting alone is not a hard
data cap. When a byte limit is configured, items without a size estimate are deferred with an
error and retried on later scans while they remain in the feed. This can include live streams.

## Manage

```bash
yt2aorg channels list
yt2aorg channels pause <channel-id>
yt2aorg channels resume <channel-id>
yt2aorg channels remove <channel-id>
yt2aorg channels set <channel-id> --interval 1h --delay 12h
```

All normal job caps, request rate limits and bot-check handling still apply. A feed or backfill hit
is checked against the local observation ledger and archive.org before a download job is made.
Public-to-members-only or deleted availability changes are persisted for inspection.

YouTube feed and backfill entries must contain valid video IDs; their watch URLs are reconstructed
rather than trusted from entries or probe metadata. Probe identities must match the observed video.
Feed redirects are restricted to the original origin.

On a bot check, the observer stops the current batch and pauses new requests to that site for at
least one hour using the dispatcher cooldown. Requests already in flight are not cancelled.
Repeated observer bot checks do not yet use an escalating cooldown.

Feed validators are saved only after all returned items are handled. Failed or quota-deferred
items are retried on later scans while they remain in the feed. This is not a durable backlog:
items can still be missed if they disappear from the feed before a successful scan.
Queued videos and live streams require explicit `public` availability; unlisted content and
sources that omit availability are blocked for manual review.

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

Running streams are queued as live jobs. The intended behavior is to request the platform's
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

With `--chat messages`, the public chat is stored as `<id>.live_chat.json` and rendered to a
self-contained `<id>.live_chat.html`. `--chat messages+avatars` additionally saves one bounded image
per author in `<id>.chat_avatars.zip`. No profile pages are visited and no cross-stream people
database is maintained.

Telegram users can run `/channels list`, `add`, `pause`, `resume`, `remove` and `set`. The same
ownership rules as `/job` apply: administrators can manage every channel, while users can manage
only channels they added.
