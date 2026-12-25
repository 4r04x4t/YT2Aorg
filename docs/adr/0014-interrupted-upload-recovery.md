# ADR-0014: Finishing interrupted uploads

- Status: Accepted
- Date: 2026-12-23
- Plan decisions: D7, D31, D32

## Context

A server can stop at any moment of an upload. The next attempt then finds an item on archive.org that
has the video's identifier and some of its files. That item may be the job's own work, or somebody
else may have archived the same video. Existing items are never modified (D31), and an identifier is
no proof: it follows from the video, not from the uploader. Until now every such job was therefore
blocked for good, although nearly always the item was its own.

The answer has to work without a new database schema and without marks in the item, whose format is
tubeup's ([ADR-0004](0004-internet-archive-format.md)).

## Decision

### The journal

- A job keeps a journal of what it sends: item identifier, planned file names, and for every file its
  name, size, MD5 and time. It is the optional field `upload` of the job's JSON options.
- An entry is stored **before** its file is sent, through the update that only the owner of the job's
  lease can make. When it cannot be stored, the file is not sent. This also stops a worker that lost
  its job: it sends nothing more after the file it is busy with.
- "Stored" means written to the disk: the queue runs SQLite with `synchronous=FULL`. In WAL mode the usual
  setting `NORMAL` can lose the last changes in a power failure, and then a file would be in the item that no
  entry names.
- A job that starts for the first time stores an empty journal, which says that it has sent nothing yet. If
  somebody else creates the item before its first upload, the video is archived, and the job is skipped. A
  job without this record, from an older version, asks the user. So does one that added files to the
  unfinished item of another run (`--fill-incomplete`), which no journal follows.
- The journal begins only after archive.org said that the item does not exist, or after the user said
  that it is theirs (see below). The job asks again right before the first file, because the download
  may have taken hours.
- The journal also says what the upload holds next to the video and what is missing
  ([ADR-0016](0016-comments-and-chat-replays.md)). The attempt that finds the item complete fetched
  nothing itself, but the user still has to learn that comments are missing.
- As soon as archive.org has confirmed a file, its entry says so. An entry also says whether the item was seen to
  hold the file.
- Right before the last bytes of a file are given to the connection, its entry gets the note `unanswered`: from now on
  archive.org may have the whole file, whatever happens to this program. See *A file whose answer is not known*.
- `info.json` is sent first and media last. `info.json` contains the second in which the attempt read
  the metadata, so no other uploader has the same one. The description, the thumbnail and sometimes
  the video are identical for everybody.

### A file whose answer is not known

archive.org can take a file whose answer never arrives, because the program is killed or the connection breaks at that
moment. The next run could send the same file twice. Three designs were compared:

| When the note is stored | Killed around the end of the file |
|---|---|
| After the answer (before) | A file that archive.org has is sent again |
| After the last byte, before the answer is read | The same, in a shorter moment: the system still delivers what a killed program has handed over |
| Before the last bytes, which are sent only when the note is on the disk | Never sent twice. If the program dies between the note and the last bytes, the job waits for a file that did not arrive |

The third one is used, because a needless question to the owner can be answered and a second upload cannot be taken
back. A small file is sent in one piece, so for it the note comes before the first byte.

"Given to the connection" is not "arrived": the system keeps the last bytes, up to some megabytes, until the network has
taken them. It still sends them when the program is killed, so then the file arrives and the job goes on by itself. When the
computer loses its power or the connection breaks in these last seconds, they are lost, and the job waits for a file that
will not come. That is the price of the rule, and the owner's retry ends it.

- A file with this note counts like an accepted one: the next run waits for the listing without using up an attempt, and
  after 24 hours (a recording: 12 hours) the job is blocked as `upload_unlisted`. Only the owner's retry sends it again.
- The same rule holds while the program goes on running. When the connection breaks after the whole file, or a gateway
  in front of archive.org says that it got no answer (502 and 504), the client does not repeat the request.
- Every other answer than success says that archive.org does not have the file. The note is removed, and the request may be
  repeated as before. That includes 500: it is the archive's own answer.
- An upload that ends before that, in the middle of a file, leaves no note. The next run sends the file without
  waiting, because archive.org stores nothing without the last byte.
- A recording keeps the note in its state file, for segments and for side files.
- A side file that the item already lists with the same content is not sent once more when an unfinished item is
  completed.

### Whose item is it?

An attempt that has a journal looks at the item before it asks the video's site. An upload that is
complete, or that archive.org is still processing, therefore needs neither the site nor the video.

Files that archive.org adds itself do not count: files with the source `derivative` or `metadata`,
and `<item>_meta.xml`, `<item>_files.xml`, `<item>_meta.sqlite`, `<item>_reviews.xml`,
`<item>_rules.conf`, `<item>_archive.torrent` and `__ia_thumb.jpg`. For all other files:

| What the item holds | Result |
|---|---|
| Every file is in the journal with the same name, size and MD5, and one of them is an `info.json` | The item is the job's own |
| A file that is not in the journal, or has other content | Blocked, nothing is touched |
| A file without checksum, no `info.json` yet, or a confirmed file is not listed yet | Ask again later |

Asking again does not use up an attempt. The first pause is a minute, then as long as already waited,
at most 30 minutes. After 24 hours a confirmed file that is still not listed blocks the job
(`upload_unlisted`): it may still arrive, so only a retry of the user sends it again. An item that is
still not proven is blocked too. A live recording does the same after 12 hours.

- The same comparison follows a verify timeout, within the same attempt. A job whose last attempt sent
  everything waits as well and does not fail. That includes an outage of archive.org, and a crash
  after the last file: such a job gets one more look at its item.
- A file that somebody removed looks like one that is not listed yet. Only an explicit retry (`jobs retry`
  or the bot's button) tells the difference: a file that the item held before and lacks then was removed
  on purpose, and nobody waits for it.
- An entry with a time in the future was written while the clock was wrong. It gets the time of the next
  look, so that the limit of 24 hours holds.

- A crash uses up an attempt, because a video could be what brings the server down. The count starts again
  when archive.org has confirmed the first of two separate streams. Side files do not count: every attempt
  sends them again.

### A part is not the video

- A job that failed or was cancelled after it had sent something still knows what is missing. When its link is
  added again, `jobs add` and the bot look at the item. If the rest is missing there, they show that job and
  how to retry it, instead of saying that the video is archived.
- Without such a job the files tell. Segments of a recording (`<id>-000001.mkv`) without the `info.json` that
  comes last are a part (`partial_item`). A lone separate stream (`<id>.f137.mp4`) is one when the site has two;
  only then is the page of an archived video read. The search over many videos knows formats and no names, so
  it notices the segments but not the lone stream.

### Finishing the item

- Everything planned is there: the job is done, without another download and without asking the site.
- The video is there: only side files with new names are added. The existing `info.json` stays,
  because it describes that video. When the site reports that the video is not available any more, the
  job is done as well: nobody can fetch the missing side files.
- The video is missing: the video is downloaded again. The new side files replace those of the
  earlier attempt, so that they describe the video that follows.
- Only files of an item that is proven, or declared by the user, to be the job's own are ever replaced,
  and no file is ever deleted. A second thumbnail in another format is left out.
- With `streams: separate`, one of two media files may be there under a name that the new download
  does not have. Adding both new files would leave three, so the job is blocked with a reason of its own
  (`other_streams`). It names the file, which the user can remove before a retry.
- A video whose upload was cut off in the middle may, against expectation, still arrive. A new download with the same
  file name replaces it. One with another name (`.mp4` instead of `.webm`) waits until 2 hours after
  the cut, because a second video could not be taken back.

### When there is no proof

Jobs that were interrupted before this version have no journal, and an older version that runs a job
drops the field. Both end in the block of before. The user can open the item and say that it is
theirs: `yt2aorg jobs retry --item-is-mine <id>`. This stores the item's identifier with this one job,
which may then complete this one item, now and after further interruptions. If it holds no video yet,
files of the same name are replaced; otherwise only missing files are added.

A job that an older version left after a refused upload has no journal either. The retry notes its item, so that it is not
taken for archived while something is missing (`unfinished`):

| The item holds | Job |
|---|---|
| The video without an `info.json` | Blocked (`item_ownership_unverified`) |
| Both, without a description or a thumbnail | Blocked (`side_files_missing`), with the names of what is missing |
| All of them | Skipped as archived |

Some videos have no description, and the item cannot tell. The page of the video could, but asking it for every such job
costs requests to the site for a small file, so the owner is asked. `--item-is-mine` adds what the site has and touches
nothing that is there. `jobs cancel` leaves the item as it is.

The job keeps a journal of what it sends to such an item too. It is not needed as proof there, but it
tells what archive.org may still have to list, so that no video is sent twice. Before the first entry
nobody knows what the item was meant to hold. A lone separate stream (`<id>.f137.mp4`) then does not
count as the video: the new download shows which stream is missing. Version 0.1 sent files in the order
of their names and could leave such an item.

The question whose item it is does not help when nobody can tell which video it holds: the page's
address differs from another one only in a private part that is not published
([ADR-0004](0004-internet-archive-format.md)). A job that sent nothing to such an item stays blocked
as `item_uncertain`, also after a retry, and `--item-is-mine` is not offered for it. The user may own the
item of the other video, and the job would then end as done although its own video is nowhere.

For a live job, `--item-is-mine` allows adding segments to an item that holds other footage.

### When archive.org does not answer

A look-up is tried up to eight times within a few minutes. What follows depends on the last answer:

| Answer to the look-up | Job |
|---|---|
| 429, or 503 with the code `SlowDown` | Waits an hour (`archive_busy`), however often. The archive is there and asks for fewer requests |
| 503 without a code | Waits without using up an attempt (`archive_down`): first a minute, then as long as the outage has lasted, at most an hour. When 24 hours have passed without any other result, further ones use up attempts, and the job ends as failed |
| Anything else, or none | Uses up an attempt |

A bare 503 used to use up an attempt too, so an outage of some minutes could end every job in the queue as failed. A limit is
still needed: a job that waits for ever is not noticed by anybody. The beginning of the outage is stored with the job. Another
result, or the owner's retry, ends it.

## Consequences

- A stop, a crash, a lost lease, a verify timeout or a refused file no longer leaves an item of a
  queued job unfinished. `jobs retry` and the bot's Retry button continue the same item.
- A journal holds the last 500 files, at most about 100 kB. An item with more files is uploaded, but
  blocked after an interruption. Older entries of jobs that were interrupted very often are dropped;
  an item that still holds such a file is blocked too.
- `yt2aorg archive` looks at the item again before its first file as well.
- That look finds nothing while archive.org does not list a new item, which takes minutes and sometimes hours. So the
  programs that use one data directory take turns: whoever works on an item keeps the file `items/<identifier>.item`
  there locked (`ports.ItemClaims`, `internal/adapters/itemclaim`). A command skips a video that a job has and names the
  job. A job whose video a command has waits and looks again every minute, without using up an attempt. What was sent and
  is not listed yet stays noted in the file, for a day at most. The system releases the lock when a program ends.
- What is sent once must not be sent again later either, so `yt2aorg archive` keeps a journal like that of a job. It is in
  the job database (`sent_uploads`, one entry for each item), which commands and the queue share. Before anything is sent
  to an item, a command looks at the entry and at the journals of all jobs for the same item; a job looks at the entry and
  at the journals of the other jobs. A file in there that archive.org has or may have, and that is not listed, holds the
  upload back:

  | Who asks | Who sent it | Result |
  |---|---|---|
  | a command | an earlier command | blocked; the message names `yt2aorg jobs retry <item>` |
  | a command | a job that goes on by itself | skipped, as before; the job is named |
  | a command | a job that stopped or was cancelled | blocked; the message names `yt2aorg jobs retry <job>` |
  | a job | a command or another job | waits like for its own upload, and is blocked as `upload_unlisted` after 24 hours |

  The entry is dropped when archive.org lists everything, or stored nothing. Otherwise only the owner's `jobs retry` with
  the item, or with a job that stopped for it, drops it. There is no flag of `archive` for that, because a command can take
  a whole channel, and the word of the owner is about one item. When the database cannot be read, nothing is sent.
- The journal of a command says only what not to send. It does not prove an item to be the user's own: an unfinished item
  still needs `--fill-incomplete`, as before.
- Two servers with the same account and separate data directories are not protected from each other until archive.org
  lists the item. archive.org refuses the later one only when the accounts differ. Live recordings take no part in the
  turns either: each segment has a name of its own.
- When the archive needs more than 2 hours to list a video whose answer was lost, and the site
  then delivers another container, the item can end up with both.
- Derived files such as the web player's version are made after the last file. If the video was
  removed from its site before a missing side file could be added, archive.org may not make them.
- `yt2aorg archive` has no queue and does not continue an unfinished item by itself. Media goes last there too, so with the default
  `streams: mux` an interrupted run leaves an item without media, which `--fill-incomplete` completes.
  With `--streams separate` it can leave one of two streams. `--fill-incomplete` takes such an item for
  complete, because it holds a media file; the queue (`yt2aorg jobs add`) does not have this gap.
- A job that was added with `--fill-incomplete` for an item of another run has no journal of that item.
  After an interruption it is blocked and needs `--item-is-mine`.
- Live recordings keep their own evidence, see [ADR-0013](0013-live-recording-pipeline.md).
