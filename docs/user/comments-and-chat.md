# Comments and chat replays

YT2Aorg can archive the public comments of a video and the chat replay of a finished stream in the same
item as the video. Both are **off by default**.

## Turn them on

For everything, in `config.yaml`:

```yaml
comments: top              # off, top or all
chat: messages             # off, messages or messages+avatars
```

For one run or one job:

```bash
yt2aorg archive --comments all --chat messages <link>
yt2aorg jobs add --comments top --comments-limit 200 <link>
```

For one watched channel; without these options it follows `config.yaml`:

```bash
yt2aorg channels set <channel-id> --comments top --chat messages+avatars
```

In the Telegram bot: `/channels set <id> comments=top comments-limit=200 chat=messages`.

`--dry-run` and the bot's preview say what will be archived with the video, for example how many comments
the page shows and whether the stream has a chat replay.

| Setting | What you get |
|---|---|
| `comments: top` | the comments the site considers most relevant, each with up to 10 replies; 500 by default |
| `comments: all` | every comment, newest first; 5,000 by default |
| `chat: messages` | the chat replay with names and badges |
| `chat: messages+avatars` | the same with the profile pictures shown in the chat |

The order and the limit are requested from YouTube. Other sites send all comments they have; YT2Aorg then
keeps the first ones up to the limit.

`chat` also applies to streams that are recorded live, see [Watched channels](channels.md). Live recordings get
no comments, also when `comments` is on.

**[Twitch](twitch.md)** has no comments under its videos, so `comments` does nothing there. `chat: messages`
archives the chat of past broadcasts, highlights and uploads. Clips have none, and neither has a stream that was
recorded because Twitch does not keep it. Emotes appear by their names; with `messages+avatars` the page also shows
their pictures, up to 1,000 different ones (8 MB). Profile pictures are not part of a Twitch chat.

A long broadcast with a busy chat takes a while: about half an hour for 300,000 messages. Its chat may therefore
take a quarter of the length of the broadcast, when that is more than `extras_timeout`.

## What the item holds

| File | Content |
|---|---|
| `<id>.info.json` | the metadata, now with a `comments` list as yt-dlp writes it |
| `<id>.comments.html` | the comments to read in a browser, offline |
| `<id>.live_chat.json`, `<id>.live_chat.html` | the chat replay and a page to read it |
| `<id>.chat_avatars.zip` | the profile pictures, only with `messages+avatars` |
| `<id>.chat_emotes.zip` | Twitch: the pictures of the emotes, only with `messages+avatars` |

The chat page is named after the video. Times count from the start of the stream; a message from before the
start has a minus sign, such as `-0:01:30`. Emojis are shown as they are. Those that a channel made itself
appear with their name, such as `:chillwcat:`, because they are pictures. The page needs no internet
connection.

If a limit, a lack of room or a problem left comments out, the page and the `notes` field of the item say how
many there are and why, for example "500 of about 12345 comments; the archive was set to keep no more than
that". Pages also count some comments that they do not show, so a small difference is normal and not mentioned.

## Order and limits

One video at a time: YT2Aorg downloads the video, then its comments, then the chat replay, uploads
everything to one item, checks it, deletes the local files and only then starts the next video.

- `comments_limit` and `comments_max_size` limit the comments of one video, `extras_timeout` the time for
  the comments, the chat replay and its profile pictures (30 minutes each).
- Many comments take a while: YouTube sends them in small portions, with the pause of
  `rate_limit.sleep_requests` in between. A comment takes about 0.7 kB, a chat event about 1.2 kB.
- The files count towards the disk limits and the data cap. They only use room that the video does not need.
  If there is too little for all comments, fewer are archived, with a warning.
- At most 2,000 profile pictures (32 MB) are fetched for one video.

## When something goes wrong

The video is always archived. If its comments or the chat replay cannot be fetched, the result says so:

- `archive` prints a warning below the video; the exit code stays 0.
- `jobs show <job-id>` shows the state `done` with the error kind `extras_incomplete` and the reason.
- The bot adds a sentence to its message.
- The web interface shows it on the page of the job, together with what the item holds.

What had already arrived is archived. If the site asks for a bot check, YT2Aorg keeps the finished
download, asks for no further extras and pauses the site as usual. While Twitch's chat is out of order or wants
no more requests, YT2Aorg asks again until the time for the chat is used up (`extras_timeout`, or a quarter of the
broadcast when that is more); the channel and its streams are looked at meanwhile. A few missing profile pictures, for example
of deleted accounts, are mentioned by `archive` but do not count as a problem of the job.

**Look at the numbers in the result.** A site can stop sending without an error:

- "3 of about 4000 comments" without a warning means that the page sent no more than that.
- "chat replay (340 events, the last one at 0:00:12 of 3:10:00)" may be a stream in which nobody wrote after the
  first seconds, or a replay that ended early. YT2Aorg cannot tell the difference and does not warn.

**An item that is already on archive.org stays as it is**, also your own: YT2Aorg does not add comments or a
chat replay to it later. Turn the options on before you archive a video.

## Privacy

Comments and chat messages are public, but they were written by people. YT2Aorg stores what the video's page
shows and nothing else: it visits no profile pages and keeps no list of people across videos. Your own
address and session are removed from the files; the texts of the comments are not changed.
