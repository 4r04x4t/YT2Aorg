# ADR-0019: Twitch: past broadcasts, streams and chat

- Status: Proposed. The owner asked for Twitch on 2026-12-23; three points
  [need his decision](#for-the-owner-to-confirm)
- Date: 2026-12-23
- Plan decisions: D7, D8, D16, D20, D23, D28, D35, D36
- Differs from: D20 and D35, see decision 1. Amend them when the owner has confirmed it.

## Context

The owner asked for the past and the current broadcasts of a Twitch channel. Three things make Twitch different
from YouTube:

- **Past broadcasts are deleted**, after 7, 14 or 60 days depending on the account (help.twitch.tv, December
  2026). Archiving is a race. Highlights and uploads stay.
- **One stream has two numbers.** While it runs, yt-dlp reports the stream (`twitch:stream`, number of the
  stream). Its past broadcast exists from the first second under another number (`twitch:vod`, `v…`), when the
  channel keeps past broadcasts. yt-dlp gives every stream of a channel the same address.
- **yt-dlp has no chat of Twitch.** The code for it was removed because Twitch switched the interface off.

Checked on the real site on 2026-12-23 with yt-dlp 2026.12.12: a finished and a running past broadcast, a channel
that keeps none, an offline channel, the list of a channel and the request for the chat. The address of a stored
broadcast contains the number of its stream and its start.

## Decision

1. **The past broadcast replaces recording whenever Twitch keeps a public one.** The job waits for the end and
   archives one file with chapters, picture and chat, without advertising and from the first second. This departs
   from D20 and D35, which want every stream recorded while it runs, because videos "often become members-only,
   edited, or deleted after the stream". The price: when the channel deletes or hides the broadcast before the job
   runs, the stream is lost. `twitch.live: record` records every stream through its past broadcast instead.
2. **Without a public past broadcast the stream is recorded from now on.** The item, the preview and the job say
   that the beginning is missing. A past broadcast for subscribers counts as none. A list that lacks the running
   broadcast is weak evidence, so the program asks again before the first upload. If there is one by then, a video
   job takes over, and the recording is deleted without having been published. That needs room for the whole
   broadcast, twice; while the stream runs, for one of 12 hours. Without it the recording stays: it is there, and
   a job that finds no room archives nothing.
3. **Identity.** With a past broadcast the item is `twitch-vod-v<number>`, whether it was found live or later.
   Without one it is `twitch-stream-<number of the stream>`, never the name of the channel, with the address
   `https://www.twitch.tv/<channel>?stream=<number>`. A past broadcast whose stream was recorded already leads to
   the existing item.
4. **Oldest first, without a new column.** The job of a past broadcast is due since the start of the broadcast. The
   queue takes jobs in the order of that time. The job keeps it as its place (`JobOptions.Place`), so neither a
   restart, a failed attempt nor a pause of the site puts it behind a long backlog of videos that nobody deletes. When
   it has used up its attempts, a watched channel starts it again while Twitch shows the video: after 6 hours, then
   once a day.
5. **Deletion date.** Twitch does not tell which time applies to a channel. The program names the earliest and the
   latest day, and one day only when the channel still shows a broadcast that is older than 15 days. It adds
   "unless it is a highlight or an upload", because yt-dlp does not tell which one a link is. It warns about
   `test_collection`, which archive.org empties after about 30 days, and does what the user says.
6. **The chat is asked without a login**, with the request that Twitch's own page sends. The login is used only when
   the rules of [ADR-0018](0018-login-sessions-and-access.md) have found that the video itself is not for everybody. If
   a public video had a chat that is refused, the login would publish something that is not public. A stored login is
   lent for one request like to yt-dlp. A failure of the chat never costs the video.
7. **Logins.** What may be archived, and where it goes, is decided by ADR-0018. Below that, Twitch is asked without the
   login first, also when a request comes with one. If it then says "subscriber-only", the login is used and the video
   counts as `subscriber_only`. Whatever Twitch shows without it counts as `public`: that is exactly what it means, and
   nobody has to ask a second time. The page is read again for the download, because the links in older metadata carry
   the login that has read it. A recording and its description never get the login, so a stream for subscribers is not
   recorded; the login is not blamed for that refusal.
8. **Advertising** exists only in direct recordings. The recorder leaves out the parts that the playlist marks and
   lists them. When it does not understand the playlist, it says that advertising may be included.
9. **The end is believed only 15 minutes after it, and only from the playlist.** yt-dlp reads the playlist of a past
   broadcast once, and decides by the preview picture whether the broadcast is over. A video whose start plus length is
   less than 15 minutes ago counts as unfinished, whatever else Twitch says about it. After that, `EXT-X-ENDLIST` in its
   playlist decides, with and without a picture, as long as the stream can still run (49 hours after its start): each
   loss of the connection makes a broadcast shorter than the time that has passed. The file is compared with the
   playlist, or with Twitch's length when that has no end. More than 1 % and ten seconds less is an incomplete
   download, because an item is never replaced.
10. **What Twitch may have deleted is not thrown away.** The finished download of a queued job outlives the attempt: a
   stop of the server while the chat is read or the files are uploaded, and failed uploads. The next attempt uses it
   without asking Twitch. After an error of yt-dlp, the pieces that are there are kept for the next attempt; not
   after a stop, which can cut off a piece. The directory goes when archive.org lists the video, not already when it has
   accepted the files: until then it is the only copy. When the job is blocked or fails, the download stays for 30 days,
   so that a retry can go on with it; cancelling the job deletes it. `jobs show` names the folder. A job with a finished
   download may be cut off twice as often as another one before it ends as `attempts_exhausted`. A file in the directory
   names the job list that it belongs to, because two lists can share a work directory: a directory whose job is not in
   the list of this server is never deleted, only logged. It is not counted in `max_work` while its job waits. The free space is always respected. When a full disk holds the queue, a job with a finished
   download goes on: it needs no room and gives some back. A video that would fit without such a download waits for it
   instead of being blocked, unless the job of that download has ended.

   The next attempt judges the download again before anything is sent, with the best knowledge there is: a note in the
   directory says for whom the video was when it was captured. Footage that everybody could see is published, also when
   the channel has closed or deleted the video since. Footage of a closed video goes where the choices and
   confirmations of that moment send it, which can have changed. Twitch is not asked again: it may have deleted the
   video, and a later answer says nothing about what was public before.
11. **A refusal by Twitch (429, 403) does not stop everything.** A direct recording asks again after 30 seconds, for half
   an hour, because nobody can fetch later what is not recorded. A refusal of the chat ends only the chat. When the
   site has to rest, it rests for 5 minutes and not for an hour as after YouTube's bot check.

### Watched channels

A Twitch channel has the ID `twitch-<name>`. Adding it asks Twitch once whether the channel exists; without an
answer it is added all the same. Each check lists its past broadcasts and what runs now. Highlights, uploads and
clips stay on Twitch and are listed once a day. The ledger got no new column: the start of a broadcast is its
publication date, and the start of the oldest one in the list is stored next to the times of the daily lists.
archive.org is asked about a video before Twitch is, and the job of an address before both.

A recording that failed after it had captured something gets one more try when the stream is over, like every other
live job (ADR-0013): the rest may wait on the disk. If the channel shows a past broadcast of the stream by then, that one
is archived instead.

A renamed channel looks like one that is offline, so failed checks in a row are counted, shown in the list and told
after the third one. The count is stored next to the times of the daily lists, too.

Unknown availability is no reason to refuse a video: most other sites never report one.

### Direct recording

- **Reading the playlist.** The recorder reads it itself only when it consists of plain MPEG-TS segments. Everything
  else goes through yt-dlp, and the report says `unknown` about advertising.
- **Marks.** Advertising is a DATERANGE with the class `twitch-stitched-ad` or an ID that begins with
  `stitched-ad-`, or `Amazon` in the title of a segment. A range without an end is not trusted. Nothing else is ever
  left out.
- **The clock inside the segments** decides how a segment continues the recording. If it does not fit, ffmpeg begins
  anew with the same playlist address, because every new address may begin with advertising.
- **Dates of the files.** ffmpeg's segment list does not show a gap that lies exactly between two files, so a file is
  dated by its own start.
- **After a restart** the clock of the stream is not known any more. The dates in the playlist tell which segments the
  recording has already. It goes on with the first one that is missing, so a restart that is shorter than the playlist
  loses nothing, and the length of a longer gap is exact. Without dates it begins three segments before the end, like a
  player, and the clock of the computer gives the length of the gap.
- **The end** is believed after two answers that are two minutes apart, because a channel that loses its connection for
  a moment goes on with the same number.
- **Slow uploads** do not stop a recording. The free space and `max_work` do; it goes on as soon as one file is
  uploaded.
- **What counts as archived.** An item of a recording that lacks its info.json holds only a part of the stream: the
  recording still runs, or it failed. It does not count, so the past broadcast is archived in an item of its own. A
  recording that is over counts, also when its beginning or its end is missing; the report and the job say so
  (`recording_incomplete`). A link to a past broadcast does not tell its stream, so archive.org is asked once more when
  the page has told it.
- **What became of the end** is in the report, too: the playlist had an end, or the recorder was not there, or nobody can
  tell. A recording without its end is done, with the error kind `recording_incomplete`.
- **The report** `<number>.recording.json` is archived with every direct recording: archive.org takes the `notes` of an
  item only with its first upload, and later gaps would not be in them.

### Stopped jobs

A job that is interrupted because the server stops keeps its place in the queue. Before, it went behind everything
that was due by then, so a restart sent the oldest broadcast to the end.

## For the owner to confirm

1. **Archive after the end.** A stream that Twitch keeps as a public past broadcast is archived after its end and not
   recorded while it runs (decision 1). This is the default; `twitch.live: record` changes it.
2. **A hole in a broadcast.** When a piece of a broadcast is gone for good and Twitch is about to delete the rest,
   nothing is archived today. The other way would be an item that names the hole.
3. **The download of a blocked or failed job.** It is kept for 30 days, because Twitch may have nothing left to download.
   Several large ones can fill the disk; `yt2aorg jobs cancel` deletes the download of a job.

## Rejected

- Recording every stream as a safety net, in addition to the past broadcast: twice the data, and two copies that
  somebody has to compare.
- Using the login for the chat of a public video, see 6.
- `--live-from-start` on a channel: yt-dlp takes the newest video of any kind that is younger than the stream, so a
  highlight that is published during the stream would be recorded instead.
- Identifiers with the name of the channel: the second stream of a channel would count as archived.
- Putting a past broadcast that shows up late into the item of the recording: two videos in one item.
- Fetching the chat over several connections: faster, but more likely to be blocked.
- A new column for the deletion date: the start is enough to calculate it.

## Differences from tubeup

`twitch-stream-<number>` and its `originalurl`; tubeup uses the name of the channel. The description, the channel
and the games, which tubeup leaves empty, are filled in.

## Consequences

- A stream whose past broadcast the channel deletes before its job runs is lost, unless `twitch.live: record` is
  set. While a backlog runs, that can take many hours.
- A stream that Twitch does not keep is not recorded while a daily limit in bytes is set, when the day's number of
  videos is used up, or during quiet hours. There is no video of it afterwards. `channels add` and
  `channels list` say so for the limits.
- The chat depends on a request that Twitch does not document. When Twitch changes it, videos are still archived.
- A piece that is missing in the download for good keeps the broadcast from being archived, because an item with a
  hole is never published (see [For the owner to confirm](#for-the-owner-to-confirm)).
- Each question about a broadcast of the last two days costs one more request, for its playlist.
- A broadcast through which a running stream is recorded is read to the end once. Until its playlist has grown, nothing
  is fetched again.

## Not verified on the real site

The live recording without advertising, and how a stream turns into its past broadcast: how many minutes after the
end the picture appears, whether the length is final then, and how soon a new stream is in the list. The messages
for a broadcast for subscribers, with and without a login. Emotes. HEVC and AV1. Until a real stream was recorded
correctly, live recording of Twitch is not called reliable.
