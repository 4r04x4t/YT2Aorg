# ADR-0016: Comments and chat replays next to a video

- Status: Accepted; changed by [ADR-0022](0022-archive-first.md) (the row "Requests")
- Date: 2026-12-23
- Plan decisions: D5, D7, D23, D28, D32, D33, D34; proposal P3 (comments), accepted by the owner
- Supersedes: the last point of [ADR-0004](0004-internet-archive-format.md) (no `live_chat` for
  finished streams)

## Context

An item held the video, `info.json`, description, thumbnail and subtitles. The owner wants
everything of a video in one go: download the video and its comments, live chat and thumbnail, keep
them on the disk meanwhile, upload them to one item, then start the next video.

Measured on the owner's server with yt-dlp 2026.12.12 (three videos of one channel): 4 comments took
2.2 kB, 107 comments of 104 people 72 kB, a chat replay of 340 events 408 kB. That is about 670 bytes
per comment and 1.2 kB per chat event. The runs took 14, 25 and 13 seconds.

## Decision

### Separate runs of yt-dlp, after the download

The media, the comments and the chat replay are fetched by three runs, one after another. A single run
(`--write-comments --sub-langs all` with the download) would save requests, but:

| | One run | Separate runs (chosen) |
|---|---|---|
| Order inside yt-dlp | comments and chat come **before** the media | the media is complete first |
| Signed media URLs | grow old while thousands of comments load; they are valid for some hours | used at once |
| An error or a time limit | ends the run, and with it the download | costs only that extra |
| A bot check | cannot be told apart from one for the video | known to concern the extra |
| Requests | none in addition | comments: the video page once more, without its player ([ADR-0022](0022-archive-first.md)). Chat: none, because yt-dlp gets the metadata of the download (`--load-info-json`) |

Most requests are for the comments themselves, page by page and once per thread of replies, and they are
the same in both cases. `rate_limit.sleep_requests` applies to them. The additional lookup is
the price for never losing a video.

- `comments: top` asks for the most relevant comments with at most 10 replies each, so that one long
  discussion does not use up the limit. `all` asks for the newest first.
- The run for the comments also returns the ID of the video. When a link such as "the newest video" leads
  to another one by then, the comments are dropped with a warning.
- Nothing is requested when the page announces no comments or has no chat replay.
- The comments, the chat replay and its pictures have `extras_timeout` (30 minutes) each. After that,
  yt-dlp is interrupted as with Ctrl+C. It then writes the comments
  it has. Windows has no such signal; there the comments are lost. A chat replay that ends early keeps
  its complete lines.

### Losses that yt-dlp does not report as errors

yt-dlp 2026.12.12 ends normally, with a final number of comments, in three cases: YouTube answers a page
without its data, a thread of replies stays without data, or the same comments come again. Tried offline
with yt-dlp's own YouTube code and made-up answers: 3 of 4,000 comments, exit code 0.

- `raise_incomplete_data` turns the first case into an error. The warnings for the other two are recognised by
  their text. All of them mean "not complete".
- Because these texts can change, the number of comments is compared with the number on the page, too. A
  difference of up to 5 % and 2 more is normal, because sites also count comments that they hide. When more are
  missing and no limit explains it, the page, the item's notes and the result say "3 of about 4000
  comments". That alone is no warning: a video with many removed comments would always get one. No comment at
  all on a page that announces some is a warning.
- A chat replay can end early in the same way, and yt-dlp cannot tell that from its real end. Few viewers and an
  early end look alike, so there is no warning. The result says how far the replay reaches: "340 events, the
  last one at 0:00:12 of 3:10:00".

### The video comes first

- Whatever happens to an extra is a warning in the result (`extras_incomplete` in a queued job, whose
  state is still `done`). Only the end of the whole run stops the upload. Single missing profile pictures are
  mentioned by `archive`, but do not mark a job, because people delete them.
- A bot check pauses the site as usual: no other video is started, and no second extra is requested.
  The finished download is uploaded.
- Room on the disk and in the data cap is claimed separately and only from what nobody needs, without
  waiting. With too little of it, the comments shrink, a page is left out or the extra is skipped, each with a
  warning that names what was short. The room for a chat replay begins with 60 MB, 170 MB with pictures, and
  grows with the replay; what it does not need goes back as soon as its size is known. Otherwise it would keep
  other videos waiting when several are downloaded at once.
- The downloaded and uploaded bytes of the extras count towards the data cap. When the bytes of an extra cannot
  be recorded, they are added to the next record. Only when the upload itself cannot be recorded is it
  refused, as for a video without extras.
- At most 2,000 profile pictures and 32 MB of them are requested for one video, and no more after 5
  failures in a row.
- Limits: 500 comments for `top`, 5,000 for `all`, 20 MB per `info.json`, all configurable; 500 MB per
  chat replay. The byte limit is applied to a stream, so that a document of any size needs little memory.

### What the item holds

- `info.json` with `comments`, as yt-dlp writes it. `comment_count` is the length of the list. When
  comments are missing it stays the number the page announced.
- `<id>.comments.html`: a page without script, links or external requests; everything is escaped. It
  shows names as text and no pictures.
- `<id>.live_chat.json` as the site sent it, `<id>.live_chat.html` and, with `messages+avatars`,
  `<id>.chat_avatars.zip`, made by the same code as for live recordings. The page has the video's title, shows
  emojis as characters (one that a channel made only by its name) and gives messages from before the start a
  negative time. YouTube puts all of these at the position 0 and tells the time only as text.
- When a limit, a lack of room or an error left something out, the page and the item's `notes` field say how
  many of how many comments there are and which of these was the reason. Complete items get no note and stay
  exactly like tubeup's.
- The privacy scrub covers every comment except its text, names, IDs and age: an address that somebody
  typed is not the downloader's.

### Boundaries

- Off by default. Set in `config.yaml`, per channel, per job or on the command line. A channel without
  its own value follows the server's.
- Live recordings get the chat, but no comments. Their jobs keep the setting all the same, because a stream
  that is over before it was recorded is archived as an ordinary video.
- Only what the public page shows: no profile pages, and no list of people across videos.
- Extras belong to the creation of an item. An item that is already on archive.org stays as it is, also
  one's own; adding comments to it later needs its own decision about ownership (see ADR-0004).

## Consequences

- An item with extras is created a little later, at most by these time limits.
- A video whose comments failed cannot get them later through YT2Aorg.
- Channels that already had `chat` set for their live recordings now also get the replay of finished
  streams that are archived as ordinary videos.
- Updates of yt-dlp can change the comment and chat code. Integration tests run the real yt-dlp against a local
  test site, and its own YouTube comment code with made-up answers.
- The replay page is made while the finished video waits for its upload. That needs the chat processor that
  streams the page and stores each picture once. The one before it needed about 550 MB of memory for 40,000
  events with pictures of 4 kB; a test guards this.
