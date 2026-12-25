# Twitch

YT2Aorg archives past broadcasts, highlights, uploads, clips and running streams of Twitch, with the chat
of past broadcasts. The channel's owner decides whether a video may be published. Archive your own channel, or
one whose owner allowed it.

## What you can send

These links work on the command line, in the Telegram bot and for watched channels:

| Link | What is archived |
|---|---|
| `https://www.twitch.tv/videos/2960555530` | this past broadcast, highlight or upload |
| `https://clips.twitch.tv/<name>` or `https://www.twitch.tv/<channel>/clip/<name>` | this clip |
| `https://www.twitch.tv/<channel>` | all past broadcasts, and the stream that runs now |
| `https://www.twitch.tv/<channel>/videos?filter=archives` | all past broadcasts |
| `https://www.twitch.tv/<channel>/videos?filter=highlights` (or `uploads`) | these videos |
| `https://www.twitch.tv/<channel>/clips` | its clips |
| `https://www.twitch.tv/<channel>/live` | only the stream that runs now |
| `https://www.twitch.tv/collections/<id>` | the videos of a collection |

On the command line `--sections` selects parts of a channel: `broadcasts`, `highlights`, `uploads`, `clips` or
`all`. Without it you get the broadcasts.

```bash
yt2aorg archive --dry-run --collection my_collection "https://www.twitch.tv/<channel>/videos?filter=archives"
yt2aorg jobs add --collection my_collection --sections broadcasts,highlights "https://www.twitch.tv/<channel>"
```

A dry run shows what would be archived and uploads nothing.

## Past broadcasts disappear

Twitch deletes past broadcasts by itself: after 7 days on most channels, 14 days for affiliates and 60 days for
partners and for streamers with Prime or Turbo. Highlights and uploads stay.

- The dry run and the bot's preview say when. Twitch does not tell which of the three times applies to a
  channel, so you normally see the earliest and the latest day. When the channel still shows a broadcast that is
  more than 15 days old, it keeps them for 60 days, and you see one day.
- The server archives the oldest broadcast first, also before other videos that already wait in the queue. A pause
  of the site or a failed attempt does not cost it that place.
- A finished download stays on the server until archive.org lists the video. You can restart the server while the chat
  is read or the file is uploaded, also when Twitch has deleted or closed the broadcast meanwhile. This applies to jobs
  of the server, not to `yt2aorg archive`. When the job fails for good or is blocked, the download stays for 30 more
  days: `yt2aorg jobs show <id>` names its folder, `yt2aorg jobs retry <id>` goes on with it, and
  `yt2aorg jobs cancel <id>` deletes it. If such a download fills the disk, its job goes on while the others wait for
  free space.
- **`test_collection` is no place for them.** archive.org deletes what is in there after about 30 days. By then
  Twitch may have deleted the original, too, and the video would exist nowhere. YT2Aorg warns you, but it does
  what you say.

## What the item holds

The video in the best quality that Twitch offers, its title, the streamer, the date, the chapters with the names
of the games, the preview picture and, with [`chat: messages`](comments-and-chat.md), the chat to read next to
the video.

- There are no comments, because Twitch has none under its videos. The setting `comments` does nothing here.
- Music that Twitch muted is silent in the archived copy, too: Twitch hands out nothing else.
- A stream that was recorded while it ran was described at its beginning, so its description names no length and no
  chapters.

The length of the downloaded file is compared with what Twitch has. A broadcast that is cut off is never archived.

## Streams that are running

| Twitch keeps the stream as | What happens |
|---|---|
| a past broadcast that everybody can watch | The job waits for the end and then archives all of it, from the first second. It looks every 30 minutes and gives up after 72 hours. |
| nothing, or a past broadcast for subscribers only | The stream is recorded from now on. What was before is missing, and the item says so. |
| a stream that only subscribers can watch | It is not recorded, with or without a login. |

Waiting costs almost nothing and gives one complete video. Its price: when the channel deletes the broadcast
right after the stream, it is gone before the job runs. For a channel that does this, record every stream while
it runs, in `config.yaml`:

```yaml
twitch:
  live: record             # past-broadcast (default) or record
```

Streams of which Twitch keeps nothing are recorded one at a time. When several of your channels may stream at
once, raise `threads.live`, or the beginning of the second one is missing.

When Twitch shows a past broadcast after all, before anything of the recording was uploaded, another job archives
that one from its first second. The recording is deleted, and its job ends as `skipped`. That happens only when the
broadcast fits on the disk: while the stream runs, there has to be room for one of 12 hours. Otherwise the
recording stays, and the item says why its beginning is missing.

### What such a recording holds

The item of a recorded stream is called `twitch-stream-<number>` and has one video file for every 45 minutes, and the
`info.json`, the description and the preview picture as Twitch showed them during the stream. It has no chat, because Twitch keeps the chat only together with a past broadcast; the preview and the item say so.
The `notes` field says when the recording begins and how much of the stream was before that. The file
`<number>.recording.json` says it exactly:

| Entry | Meaning |
|---|---|
| `stream_started_at`, `first_captured_at` | when the stream and when the recording began |
| `advertising` | `removed`: Twitch's advertising was left out. `unknown`: it may be in the recording, because Twitch did not mark it in the expected way |
| `gaps` | what is missing in between: `at_seconds` after the beginning of the recording, `length_seconds` long, because of `advertising` or because it is `missing` |
| `end`, `last_captured_at` | `recorded`: the recording reaches the end of the stream. `missing`: the stream went on after the given time. `unknown`: Twitch took the stream away without saying that it was over |

Nobody can see what the streamer showed while Twitch sent advertising, so these parts are gaps.

You can restart or update the server during a recording. It goes on in the same item. For a few seconds Twitch still
hands out what was missed, so a quick restart loses little or nothing. After a longer one the gap is in the file.
When the stream ends while the server is off, the end is missing. The file, the job (`recording_incomplete`) and the
bot say so.

When archive.org takes the files more slowly than the stream delivers them, they wait on the disk and the recording
goes on, until only `reserve` is left or `max_work` is reached. Then it stops until one file is uploaded. What is
broadcast meanwhile is lost, because Twitch keeps nothing of such a stream. At 8 Mbit/s a stream needs about 3.6 GB
per hour.

When Twitch refuses a request during a recording, it is asked again after half a minute, for up to half an hour.

Recording Twitch streams is **experimental**: it has been tested with simulated streams only, not yet on the real site.

## Watch a channel

```bash
yt2aorg channels add "https://www.twitch.tv/<channel>" --collection my_collection
```

or in the bot:

```text
/channels add https://www.twitch.tv/<channel> my_collection
```

Twitch is asked whether the channel exists; a name with a typing error is refused. From then on `yt2aorg serve`
archives every past broadcast that Twitch still has, every new one, and the streams that Twitch does not keep.
`--sections` selects more: `broadcasts` (the default), `highlights`, `uploads`, `clips` or `all`.

- It looks every 15 minutes unless you change `--interval`. That is often enough for past broadcasts. A stream
  that Twitch does not keep is noticed only at the next look, so its first minutes are missing.
- Highlights, uploads and clips are looked up once a day. All that are there are archived; `--backfill` is not
  needed.
- A job that failed is started again while Twitch still shows the video: for the first time after 6 hours, then
  once a day. A failed recording is started again while the stream runs, and once more when it is over, so that what
  is on the disk gets uploaded. A job that you cancelled stays cancelled.
- `channels list` and `/channels list` show whether Twitch is paused and until when, how many streams are running, between which days Twitch deletes the next
  broadcast, and whether the checks work. After three failed checks in a row, the bot tells the user who added the
  channel. The usual reason is that the streamer has renamed it.

**Limits can cost you a stream.** A stream that Twitch does not keep is not recorded

- when the day's `--max-videos` is used up,
- while `--max-bytes` is set, because nobody knows the size of a stream in advance,
- during quiet hours, or while the channel is paused.

There is no video afterwards.

**They can cost you a past broadcast, too.** One that is larger than the whole `--max-bytes` of a day is never
archived: a broadcast of six hours in 1080p60 has about 20 GB, and it counts twice, for the download and the upload.
`channels list` says how many there are. One that has to wait for another day may be deleted by Twitch first.

If you added a Twitch channel with an earlier version, it is in the list as `site-…`. Remove it and add it again,
so that it is treated as described here.

## Broadcasts for subscribers

Broadcasts that only subscribers can watch are skipped, on the command line, in the queue and in the bot. An
administrator can choose something else for a channel, and somebody has to add the login of a subscriber:

```bash
yt2aorg channels set twitch.tv/<channel> --members-only keep-private
yt2aorg sessions add cookies.txt --site twitch.tv --member
```

With `keep-private` the complete item stays in a private folder on the server. With `publish` it is uploaded, but only
after you have confirmed that you may publish the videos of this channel. How to get the `cookies.txt`, and what else
to know: [Videos that need a login](login-sessions.md).

- Public videos are always fetched without the login, and so is their chat.
- What counts is who could watch the broadcast when it was downloaded. One that was public then is published, also when
  the channel has closed or deleted it before the upload.

## Space

A broadcast needs twice its size for a short time, because the downloaded pieces are joined into one file. Six
hours in 1080p60 are about 20 GB, so 40 GB have to be free. With less, the job says that there is not enough
space. On a small disk, set `twitch.live: record`: a recording needs room for only two of its files, about 5 GB.
Past broadcasts that are over already need the whole space.

By default the server pauses for the same time between videos of every site. If you had to raise
`rate_limit.sleep_min` and `sleep_max` for YouTube, Twitch can keep a shorter pause:

```yaml
rate_limit:
  sleep_min: 3m
  sleep_max: 6m
  sites:
    twitch.tv: {sleep_min: 5s, sleep_max: 15s}
```

## When something is missing

| Message | What it means |
|---|---|
| "Nothing is running there that could be recorded" | The channel is offline. Send the link of the channel to get its past broadcasts. |
| "The stream is over, and Twitch keeps no public video of it" | Nothing is left to archive. Watch the channel, so that its next stream is noticed soon after it begins. |
| "Another job archives all of it from the beginning" | Twitch showed a past broadcast after all. You do not have to do anything. |
| "Only subscribers of the Twitch channel can see this video" | It was skipped. See [above](#broadcasts-for-subscribers). |
| "The end of the stream is missing" | The stream ended while the server was off or could not record. Nobody can fetch the rest. |
| `incomplete_download`, "fragment … not found" | Twitch does not hand out a piece of the broadcast. An item with a hole is never published. The server tries five times and keeps the pieces that it has; a watched channel starts the job again for two days. If the piece is gone for good, the broadcast is not archived. |
| "The file holds … of a video of …" | The download was cut off, or Twitch lists only a part. It is tried again. |
| "Twitch lists no video at this link" | The channel has no past broadcasts, or Twitch has a short problem. Try again in a few minutes. |
| The video is unavailable | Twitch deleted it, or it has a short problem. Open the link in a browser. If the video plays, retry the job. |
| The job is done, but the chat is missing or not complete | The video is safe. The reason is in the message, see [Comments and chat replays](comments-and-chat.md#when-something-goes-wrong). |
| "Twitch knows no channel with this name", also in `channels list` | The name is misspelled, or the streamer changed it. Add the channel again with the new link. |
