# ADR-0013: Live recording pipeline, its state file and resume

- Status: Accepted
- Date: 2026-12-23
- Plan decisions: D20, D21, D22, D28, D33, D35

## Context

Live streams must be recorded from their beginning, in original quality, with bounded disk use, on
Linux, macOS, FreeBSD and Windows. The first recorder ran one yt-dlp process that wrote to standard
output and piped it into ffmpeg. It could not record any YouTube stream:

- With `--live-from-start`, YouTube offers separate video and audio only. yt-dlp cannot send two such
  formats through one pipe. It sends the video until the stream ends and then fails on the audio.
- yt-dlp downloads a live chat before the video and until the stream ends, and writes it to the wrong
  place when the video goes to standard output.
- yt-dlp keeps fragments in its working directory. Two processes there mix their media.
- Exit status 0 of yt-dlp only means that nothing new came for about 40 seconds. Exit status 0 of
  ffmpeg says nothing about completeness.
- Every interruption left a file that blocked all later attempts.

## Decision

**Rounds.** A `Record` call asks yt-dlp once which formats it selects (`bv*+ba/b`) and then runs a
round: one yt-dlp process per separate format and one ffmpeg that stream-copies everything into
Matroska segments. Formats that yt-dlp can merge itself, such as live HLS, use one process. After a
round the site is asked again. While it still reports the stream as live, another round follows with
the next sequence number.

**Processes.** Every process has its own empty private directory, the narrow environment of
`internal/childenv`, and a private copy of the cookie file, because yt-dlp rewrites that file when it
ends. Parallel fragments are switched off: with more than one, yt-dlp hands over nothing until a live
stream has ended. On Windows a job object ends the second process of the packaged `yt-dlp.exe`.

**Second input.** ffmpeg inherits a second pipe on Unix. Go cannot do that on Windows, so there the
second input is one HTTP response on 127.0.0.1. Its address holds a random 256-bit token, is good for
one request and is served by YT2Aorg, so nobody can inject media.

**Clock.** `-copyts` keeps the clock that both formats share. Announced streams are mandatory maps:
audio-only and video-only broadcasts work, and a missing announced stream is an error.

The video that the site makes of an ended stream counts from 0 instead, unless it is still a list of the
stream's fragments. Its times are therefore moved by the media time at which the recording began.
Without that, a stream that is finished from this video would look recorded already, and its end would be
lost although the job says done.

**Complete segments.** ffmpeg announces a segment before it has closed the file, and also when a full
disk cut it off. A segment counts only after the next file exists or ffmpeg has ended with status 0.
Its packets are then listed (`-f framecrc`) before it is handed over: both streams must be there. When
one stream ends, its input stays open, so ffmpeg cannot go on without it, and the site is asked. At the
end of a round a one-sided rest of more than 10 seconds is cut off and fetched again. When the site calls
the stream over and one more round brought nothing for the shorter stream, that stream has really ended.
A last round then publishes the rest with the one stream there is, and the coverage becomes unknown.

**Disk use.** Sources that can be rewound are paused while more than one complete segment waits for
the upload, so about three segments exist at once. Other sources cannot wait: what is not recorded now is
lost, however slow the uploads are. They go on until the caller stops them, which watches the free space
(`reserve`) and `max_work`. The next attempt records again at once, while the waiting segments are uploaded.

**State.** `live-state.json` in the job's work directory (mode 0600, replaced in one step) holds the
waiting segments, the next number, the media time reached and what is known about the coverage. It is
saved before a segment is handed over, and the end of the stream is saved before the last upload. A
missing file counts as delivered, so the state is also saved before files are dropped. It is not in the
database, so it needs no migration.

**Resume.** Complete leftovers are handed over first. An unfinished file is repaired by a stream copy;
an unreadable one is renamed. A rewindable stream continues 10 seconds before the old end. For that,
yt-dlp gets a one-byte `media.part` and a `media.ytdl` with the number of finished fragments, keeps the
new fragments as files (`--keep-fragments`), and YT2Aorg passes them on and deletes them. ffmpeg drops
everything before the wanted time, so a start that is too early only costs time.

A directory listing is no snapshot: on ext4, for example, it can show a fragment and leave out the one
before it, when both are finished while a large directory is read. So a number that the listing lacks is
looked up by name before it counts as missing. yt-dlp finishes the fragments in order, which makes that
answer certain.

The number of the first fragment is a guess: recorded time divided by the announced fragment length. A
stream older than 120 hours is counted from the oldest fragment that YouTube still has, so its age is
taken into account at every resume. The guess can still be too late.

- ffmpeg reports a start after the wanted time: the next round begins that much earlier, up to three
  times. Then the recording goes on with a gap.
- Nothing arrives, because the guess lies behind the last fragment: the next rounds go back by about 1 %,
  then 10 %, then to the beginning. Only when that brings nothing either is an ended stream finished. On
  a stream that is live this search begins after 5 minutes of silence; a quick end without media then
  means that the media server did not answer.

A round that found the right place corrects the numbers for the rounds after it.

**Missing fragments.** Five in a row that yt-dlp cannot get end the round, because the media address may
have expired. Whatever yt-dlp still delivers before it is gone is not used, or the missing ones would
never be asked for again. If they are also missing with a new address, the next rounds go past them: up
to 50, 500 and then 5000 fragments, with fewer and shorter retries. When a later fragment arrives, the
missing ones are asked for once more before they are given up, because the site may have refused
everything until then. After that every fragment gets the usual five retries again. When everything up
to the end of a finished stream is missing, that is its end only if the site answers 404 or 410 or if it
is five fragments or less. Otherwise the call returns an error and the next one tries again.

**Coverage.** `CoverageKnown` becomes false as soon as something may be missing: a skipped fragment, a
gap in the packets, a part with one of two streams, an interruption of a source that cannot be rewound,
or a lost state. The 10 seconds that every resume repeats on purpose do not change it, and neither does a
difference of up to 10 seconds between the ends of the two streams.

**Ending.** `Ended` is true only when the site no longer reports the stream as live and nothing it still
offers was left out. The last seconds are always asked for when the stream has numbered fragments. A
finished video in one piece is fetched when it is more than 2 seconds longer than the recording. A bot
check, an access limit or a removed video ends the call at once with its class. A source that delivers
nothing for 5 minutes is stopped. When nothing new arrives for 30 minutes, the call returns the last
error or, without one, `Ended` false. A scheduled stream is awaited for at most 10 minutes.

**Chat.** The live chat has its own process. Its failure is logged and never touches the video. After
an interruption the file is continued; if the stream is over by then, its complete replay takes the
place of the first part. A capture that fails is started again. Five in a row that each fail within 5
minutes end it. The chat gets 2 minutes to end after the video, a replay 30 minutes.

**Metadata.** The item of a recording holds `info.json`, the description and the thumbnail like every other
item. They are fetched once, after the last segment, because only then the title and the length are final, and
the choice is saved before the first upload: a later look at the page would give other content, and nothing on
archive.org is replaced. The run also keeps the last answer about the public stream and, from the first
segment on, the thumbnail. They are used when the video is deleted, closed or not reachable after the stream.
Metadata of a page that is no longer public is not published. A missing file is logged and never fails a
recording.

This `info.json` holds the fields that yt-dlp documents, chosen by an output template. The complete one cannot
be used: right after a stream YouTube offers it as single fragments, and yt-dlp would list each of them for
every format. In a test with 100,000 fragments, two formats and very short addresses that were 16 MB; YouTube
has more formats and much longer addresses.

**The end of the job.** The work directory is removed after the queue has stored that the job is done, not
before. A server that is killed in between finds the state that says "recorded" and does not record the stream
again. If it is killed right after the outcome is stored, the directory stays: the state, the chat and the
description, without footage.

**A lost entry.** The file of a segment is deleted after the ledger says that archive.org has it. If the entry
is lost nevertheless and the file is gone, the job asks archive.org: a file with that name and size in its own
item is the segment.

**Attempts.** An uploaded segment starts the count of attempts again at once, in the same transaction, so that it
also counts when the server is killed later. A recording that is cut off before it has uploaded anything gets
twice as many attempts as a video, because what is not recorded is lost.

**A failed recording.** When it has uploaded something, only its own job can add the rest. A watched channel
retries such a job once when the stream is over; the recorder then takes the rest from the finished video.
`jobs add` and the bot name the job ([ADR-0014](0014-interrupted-upload-recovery.md)). The queue never deletes a
job whose footage is not uploaded.

**A hold of the uploads.** When the spam check of archive.org refuses an upload, every further one of the account can
make it worse, so nothing is sent until the owner decides ([ADR-0010](0010-job-state-machine.md)). A stream does not
wait for that decision: what is not recorded now is lost for good.

- The job store hands out streams during a hold, and only streams. A recording asks before every upload whether one is
  held (`ports.UploadHolds`). If so, or if nobody can tell, the segment goes to the `held` directory like one whose
  upload has failed, and archive.org is not asked anything about it. The archive's client asks as well, before every try
  and before the last bytes of a file, so an upload that is under way when the hold begins does not complete either.
  archive.org stores nothing without the last byte, and the file is sent from its beginning later.
- A kept segment counts as progress, like an uploaded one otherwise. A long hold with some interruptions would use up
  the attempts.
- After the hold a running recording uploads what waits together with its next segment, in stream order. The ledger and
  the look before each upload, which exist for every recording, make sure that nothing is sent twice.
- A stream that ends during the hold gets its description, its thumbnail and its chat pages at once, because the site
  may have deleted the video when the hold is over. Then its job is put back as `uploads_held` without using up an
  attempt and frees its worker. The job store hands it out only after the hold, and then to a worker for videos:
  uploading many recordings can take days, and the workers for streams must be free for the next stream.
- The refused upload can be a segment of the stream itself. The recording goes on, and its job ends as blocked with the
  verdict. Only the owner's retry sends the rest, also while the stream still runs (`jobs retry <item>`). When the owner
  goes on without this item (`jobs cancel <item>`), the job ends as `archive_refused`, because a second spam verdict
  would hold the uploads again.
- The limits of the disk hold as before, and no upload makes room now. So recordings that are over count for `max_work`
  although no job claims their room any more, and a stream without room does not wait in silence for others: its job is
  `held_no_room`, says so, and looks again every minute. When the disk is full, that look asks nobody. It also does not
  go on with a cut-off segment as it does otherwise, because each try would take a little more of `reserve`. Nothing
  that waits is ever deleted.
- `app.HoldWatch` looks every minute. It tells the administrators that a hold has begun, that the room is enough for
  less than 12 hours or is below 10 GB, that it is used up, and that uploads go on. The estimate uses the rate of the
  streams that are recorded now.

A past broadcast that Twitch keeps is a video, not a recording. It is not handed over to a video job during a hold when
there is a recording already, and jobs for past broadcasts wait like all videos.

## Rejected alternatives

- *Holding streams as well, as the first version of the spam hold did*: the footage is lost, and a decision of
  archive.org's staff takes days.
- *Letting recordings upload during a hold*: each upload can make the verdict on the account worse.
- *One combined format (`-f b`)*: YouTube has none from the beginning, and it lowers the quality.
- *Letting yt-dlp write both formats to files*: needs room for the whole stream, twice while merging.
- *Named pipes or FIFOs*: not portable; the loopback input runs in the tests on every system.
- *Replaying from the first fragment on every resume*: a long stream would never get past the lifetime
  of its media address. It still happens, without harm, if yt-dlp ignores the resume files, and as the
  last step of the search above.
- *Keeping a cut-off one-sided rest under another name*: it would need room for up to five segments and
  rules for its removal. It is fetched again instead. If the site has deleted it in the meantime, it is
  lost and the coverage is unknown.
- *Reading fragments with our own client*: we would own address renewal, tokens and end detection.

## Security

The rule "no secret in arguments" has one exception and one refusal:

- On Windows the token of the second input is in ffmpeg's arguments. Whoever reads it before ffmpeg
  connects could read the audio once and make the round fail; nothing else.
- For live HLS, yt-dlp starts its own ffmpeg and puts the cookies of the media server into its
  arguments. When a cookie of the configured file belongs to that server, the recording is refused.
  Signed media addresses of such streams remain visible to local users.

## Consequences

- YouTube-style streams are recorded from the beginning with both streams, and an interruption costs
  about 10 repeated seconds instead of the job.
- More requests per stream: one question, one extraction per format and one for the chat, then one
  question and one extraction per format after every pause. This makes bot checks more likely.
- Each segment is read once more before it is uploaded, which needs disk bandwidth but no CPU time.
- Resuming relies on internals of yt-dlp: the resume files, the names of fragment files, and its messages
  ("Skipping fragment", "Retrying" with the HTTP status, "unable to continue", "from the last 120
  hours"). The integration tests run the real yt-dlp for this reason, and a change must be expected with
  every update.
- A place without fragments costs about 6 minutes, and a longer one more, before the recording goes on.
- An ended stream whose rest the site refuses keeps failing instead of counting as finished.
- ffmpeg grows by roughly 14 MiB per hour while it reads fragmented MP4 (measured with 9.1 and
  60 frames per second during the design work).
- A recording that could only begin in the middle is not completed from the finished video, because
  its place in that video is unknown.

## Not verified

Nothing here was run against YouTube or any other real site, and nothing was run on Windows, macOS or
FreeBSD by hand. The integration tests use the real yt-dlp 2026.12.12 and ffmpeg 8.0.1 and 9.1 with yt-dlp's own
YouTube fragment generator, but with synthetic media from a loopback server. Before live recording is
called reliable, somebody has to check on a real public stream:

- that video and audio fragments share one clock and that fragment 0 is near the start of the stream;
- that each fragment carries its own file header, also for VP9 and AV1;
- sync at the beginning, after an hour and after a cancel and resume;
- a stream that was already running for several hours, and a pause of some minutes;
- a resume of a stream older than 120 hours, which was only tested with imitated tools;
- which HTTP status YouTube returns for a fragment that does not exist and for one that it refuses;
- how fast the site reports the end, and the number of requests;
- on Windows: the second input, and that no `yt-dlp.exe` or `ffmpeg.exe` stays after a cancel.

Twitch streams in AV1 probably fail, because yt-dlp asks ffmpeg for a format that cannot be written to
a pipe. That was seen in the design work and is not solved here.
