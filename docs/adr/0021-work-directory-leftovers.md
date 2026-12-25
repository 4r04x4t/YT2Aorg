# ADR-0021: Files of a killed run are recognized by a free lock

- Status: Accepted
- Date: 2026-12-23
- Plan decisions: D5, D34, D37

## Context

Every attempt for a video works in a directory of its own, `yt2aorg-<number>`, in the work directory or on
the RAM disk. The attempt deletes it when it returns. After a crash, `kill -9` or a power failure it stayed
for ever, with the whole video. A small disk was full after a few of them.

Several programs may use one work directory at the same time: the server and `yt2aorg archive` started by
hand, or two servers. So a new run cannot simply delete what it finds. A process ID in a file does not help:
the number may belong to another program by now, and a program in a container sees other numbers.

## Decision

- The directory holds an empty file `.yt2aorg.lock` that the attempt keeps locked (`flock`, on Windows
  `LockFileEx`). The system releases the lock when the program ends, whatever ends it. A lock that can be
  taken proves that nobody uses the directory.
- `yt2aorg serve` and `yt2aorg archive` look for such directories once, before the first download, and
  delete them. The server logs path and size, `archive` prints them. A dry run and all other commands change
  nothing.
- Only a directory is deleted that is named `yt2aorg-` and a number, holds the lock file, and whose lock is
  free. Live recordings are in directories named after their job, so they are never looked at: their footage
  may still have to be published. Links are not followed, and nothing outside the work directory and the
  RAM disk is touched (`os.Root`).
- The lock file is deleted last. A directory that could not be deleted completely, for example because
  another program has a file of it open, is found again by the next run.
- A program that looks for leftovers may meet a directory that is being made at the same moment. Whoever gets
  the lock first owns it. A lock file that is missing or not empty tells the maker that the directory is lost;
  it then makes another one.
- Files in the directory whose name begins with a dot belong to its owner. The download that empties the
  directory for its second try ([ADR-0022](0022-archive-first.md)) leaves the lock file alone.
- Private files of a single yt-dlp call, such as the copy of the cookies file, are not in such a directory.
  yt-dlp needs them only when it starts, so the first call after an hour deletes them. The metadata of a video
  that a call loads is an exception: it can hold cookies of the site, so it is a hidden file in the directory of
  the video and goes with it. Copies of stored logins have locked directories of their own
  ([ADR-0018](0018-login-sessions-and-access.md)).
- A directory without a lock file was made by an older version, or on a file system without locks. Nobody can
  tell whether it is in use, so it stays, and the run says so. An empty one is deleted after an hour.

## Rejected alternatives

- *Deleting what is older than some days*: the upload of a large video over a slow line writes nothing for
  days either.
- *A lock file for the whole work directory*: two programs could not share it any more.
- *Using the files for the next attempt*: which of them are complete is not known, and the job queue already
  avoids a second download when archive.org has the video
  ([ADR-0014](0014-interrupted-upload-recovery.md)).

## Consequences

- After a crash the disk is free again as soon as the server or the next `archive` starts.
- What a yt-dlp that outlived its killed program still writes is lost, which harms nobody.
- The directory of a live job that was cancelled, or that waits for a decision, stays until somebody deletes it.
- On network file systems the lock is only as good as their support for it. A lock that cannot be taken means
  that nothing is deleted.
