# ADR-0022: Archive.org is asked before the video's site

- Status: Accepted
- Date: 2026-12-23
- Plan decisions: D31, D33, D36
- Supersedes: the "Requests" row of [ADR-0016](0016-comments-and-chat-replays.md)

## Context

The owner's rule is short: what is on archive.org is skipped. YT2Aorg did that, but it started yt-dlp first.
Measured on the owner's server, an archived video cost 12 seconds and two requests to YouTube, and one
channel has 4,349 videos, 1,465 of them archived. The site also decided about videos that need nothing from
it: one that was removed there failed, and during a bot check nothing went on.

One queued video made yt-dlp read its page five times: when it was added, to list the link, to read the
metadata, for the download and for the comments. Counted offline with yt-dlp 2026.12.12 and its own YouTube
code, each time takes seven requests (the page, a configuration, the player script, two player APIs,
two manifests). YouTube asked the owner's server for a bot check after 7 videos.

## Decision

### Archive.org first

- A link that names its site and its video needs no listing. All forms of a YouTube video link do. Entries
  of a listing are known in the same way, unless their ID is only a file name.
- For such a video, archive.org is asked before anything else, with the rules of ADR-0004: its own
  identifier through the Metadata API, then a search for its address and ID. Only a proven item with media
  ends the job. Everything else, also an item without media, is left to the run itself.
- The pause between two videos and the pause after a bot check belong to the requests to a site. An archived
  video needs none, so it does not wait for them. The dispatcher looks before both pauses. An answer "not
  archived" is used once, for at most 15 minutes, so that the run does not ask twice. A queued job still
  looks at the item once more right before its first upload.
- After a bot check, `archive` still looks for up to 50 of the remaining videos one by one, and reports them
  as archived instead of blocked.

### Many videos at once

- `ports.ArchiveSearch` looks for up to 100 videos with one search, by identifier and by address, with a
  pause of one second between two searches. The channel above takes 44 searches instead of thousands of
  requests.
- A hit counts by the same rules, applied to the fields of the search index: identifier, `originalurl` and
  `format`, the list of file formats. No media format means "unsure", and so does an incomplete answer. Up
  to 25 unsure videos are then looked up one by one.
- The index can lag behind. "Not found" therefore only means that a video gets a job or its turn; the exact
  look comes before the site is contacted.
- `archive`, `jobs add`, the bot's preview and the check of a watched channel use it. `jobs add` and the bot
  create no jobs for archived videos and say how many there are. One with an unfinished job is shown with
  that job, because the job may just be sending the files.
- A watched channel stores an archived video with an empty availability: its site was not asked. A waiting
  video is looked for once a day at most.

- When a site is paused after a bot check, `app.PauseSweep` looks for all its waiting videos together, once.
  Those that archive.org does not have wait for the end of the pause with one change in the queue. An answer
  counts for a day, so the next pause asks nothing. Before, every waiting job asked archive.org two questions at
  every pause: 5,768 in 90 seconds for a queue of 2,884 videos.
- A dry run of more than three videos reads the page of the first one that is not archived. The others are
  planned from their listing. A complete plan costs as many requests and pauses as archiving, so
  `--plan-details` has to be asked for.

### One look at the page per run

- The download starts from the metadata that the same run has just read (`--load-info-json`), as the chat
  replay did already. The metadata may be 15 minutes old at most: the links in it expire, and a video may be
  withdrawn while it waits for disk space. All checks of the downloaded metadata stay, for every run. yt-dlp gets the
  document as a hidden file in the directory of the video, so what a killed run leaves of it is deleted with
  that directory ([ADR-0021](0021-work-directory-leftovers.md)).
- When these links do not work before any media has arrived, the page is read again once. This is for sites
  whose links work only once. It is not done after a bot check or a rate limit.
- A link to one video on another site is read once: the listing returns the metadata.
- The run for the comments reads only the page. yt-dlp is told to leave out the player (`player_client=web`,
  `player_skip=js,configs`, `skip=hls,dash`). It then finds no formats, which must not be an error, so a bot
  check of the page is only a warning; the run ends at that warning.

| yt-dlp reads the page | before | now |
|---|---|---|
| `jobs add` or the bot's preview | 1 | 1 |
| list the link | 1 | 0 |
| metadata | 1 | 1 |
| download | 1 | 0 |
| comments | 1 | the page only |
| chat replay | 0 | 0 |

### Pauses

- `rate_limit.sleep_requests` also lies between two runs of yt-dlp for the same site in one process,
  whatever they fetch. yt-dlp keeps it only within a run. A live recording starts without it: what is not
  recorded now can be lost.
- `rate_limit.sleep_min` to `sleep_max` lies between two videos. The looks of a watched channel at new
  videos keep it too, and share it with the downloads. A lookup that somebody waits for (`jobs add`, a
  preview) does not, and neither does a live recording. The video after a recording keeps the pause.
- While a site is paused after a bot check, nothing asks it about a new link: neither `jobs add` nor the bot, the web
  interface or the check of a new channel (`app.keepPauses`, one resolver around all of these lookups). A link that names
  its video is queued as a video and waits like the others. A stream added at that moment is archived when it has ended.
  A channel or list is refused with the end of the pause, because it cannot be read. A lookup that meets a bot check
  begins such a pause for the jobs as well. `yt2aorg archive` and the check of a saved login are the exceptions: somebody
  asked for exactly this request.
- All runs of yt-dlp in one process share the last time of each site (`ytdlp.Pace`), whoever makes them.
- With long pauses, the check of a channel ends after 30 minutes and is continued soon.

## Consequences

- An archived video costs one or two requests to archive.org and none to its site.
- A video that archive.org has is skipped even when its site has removed or restricted it.
- The bot searches for as long as the number of videos needs, and says so when it stopped before the end.
- A second look at the page no longer happens between the lookup and the download. What was public at the
  lookup is archived, as ADR-0007 wants it.
- The search depends on `format` being in archive.org's index. If it ever is not, nothing is skipped by
  mistake; the videos are looked up one by one.
- Updates of yt-dlp can change what the options for the comments do. An integration test runs its YouTube
  code against made-up answers and counts the requests.
