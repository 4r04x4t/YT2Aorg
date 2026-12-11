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
Adding an already watched channel is rejected; use `channels set` to change its settings.

| Option | Meaning |
|---|---|
| `--interval 15m` | Periodic scan interval |
| `--cron '*/15 9-17 * * 1-5'` | Five-field cron; replaces `--interval` |
| `--delay 6h` | Earliest queue time after publication |
| `--quiet 22:00-06:00` | Pause new site requests in local time |
| `--max-videos 20` | Daily video limit; `0` is unlimited |
| `--max-bytes 50GiB` | Download-plus-upload estimate limit; `0` is unlimited |
| `--backfill` | Scan selected `--flat-playlist` sections for older videos and refresh them daily |
| `--chat off` | Live-chat mode: `off`, `messages` or `messages+avatars` |
| `--auto=false` | Store the source without automatic archiving |

## Manage

```bash
yt2aorg channels list
yt2aorg channels pause <channel-id>
yt2aorg channels resume <channel-id>
yt2aorg channels remove <channel-id>
yt2aorg channels set <channel-id> --interval 1h --delay 12h
```

Normal job caps apply to queued downloads. A feed or backfill hit is checked against the local
observation ledger and archive.org before a download job is made.
Public-to-members-only or deleted availability changes are persisted for inspection.
Discovered items are retained for retry after transient errors or daily-limit deferrals, even if
they later disappear from the feed. A bot check pauses new observer scans and defers queued jobs
for the affected site; in-flight requests may finish. The cooldown survives a restart.
YouTube backfill sections are tracked independently, so a failed section can retry without
repeating completed sections. Sources without a supported feed still use section scans each interval.

Running streams are queued as live jobs. The recorder requests the platform's available beginning,
stream-copies 45-minute segments, appends each verified segment to one item and deletes it before
exposing the next checkpoint. A restart uses the first segment number without an upload marker,
but can record the beginning again and duplicate footage. Access is checked before recording, not
throughout capture; a stream that becomes restricted afterwards could be published.
When the source offers separate video and audio formats, the downloader may stream them
consecutively rather than multiplexing them; recordings can therefore lack audio or be incomplete.

With `--chat messages`, the public chat is stored as `<id>.live_chat.json` and rendered to a
self-contained `<id>.live_chat.html`. `--chat messages+avatars` additionally saves one bounded image
per author in `<id>.chat_avatars.zip`. No profile pages are visited and no cross-stream people
database is maintained.

Telegram users can run `/channels list`, `add`, `pause`, `resume`, `remove` and `set`. The same
ownership rules as `/job` apply: administrators can manage every channel, while users can manage
only channels they added.
