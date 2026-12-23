# ADR-0004: Native Internet Archive client, tubeup-compatible items

- Status: Accepted
- Date: 2026-12-10
- Plan decisions: D7, D8, D17, D30, D31, D32

## Context

tubeup is the established archiver for video sites; thousands of items use its identifier and
metadata layout. Depending on its Python stack would defeat the single-binary goal.

## Decision

- A native Go client for the IA-S3 and Metadata APIs.
- Items match tubeup exactly: identifier `sanitize(<extractor>-<display_id or id>)`, files named
  `<id>.<ext>`, and the metadata fields `mediatype`, `creator`, `collection`, `title`,
  `description`, `date`, `year`, `subject`, `originalurl`, `licenseurl`, `channel`, `scanner`.
  Golden tests compare our output with tubeup's for the same fixtures.
- Multi-site from the first release, with fixtures per supported site.
- Channel and playlist jobs require an explicit collection.
- Any YouTube link form resolves to a canonical target; channels are stored by `UC…` ID and each
  section (Videos, Shorts, Live, Playlists, Podcasts, Releases, Courses, Posts) is a selectable source.
- Nothing already on archive.org is archived again: ledger, tubeup identifier and `originalurl`
  search are checked before any download; existing items are never modified.
- An identifier alone does not prove that two videos are the same. yt-dlp names videos from direct
  links and unknown sites after the file (`generic-video` for every `…/video.mp4`), and identifiers
  cut to 100 characters or stripped of non-ASCII characters are not unique either. For these the
  item's `originalurl` is compared with the video's address. A different source is a conflict: the
  video is reported as blocked, not as archived, and nothing is uploaded into that item. An item
  without `originalurl` still counts as a match, and so does one that carries the `originalurl` set
  with custom metadata for this run. The identifier itself stays tubeup's; archiving the second video
  under a suffixed identifier needs its own decision.
- Files are appended to an item only after comparing them with its listing. A file of the same name
  with other content is never replaced.
- Rejected access keys and "access denied" are permanent. The keys are checked once before the first
  download with the `check_auth` request of the `internetarchive` library; when that gives no answer,
  or an error that does not mention the keys, the first rejected upload settles it.
- `info.json` is scrubbed of the downloader's IP address, proxy addresses, session values and
  local paths before upload (tubeup issue #192).
- Deliberate deviation: tubeup uploads the `live_chat` replay of `was_live` videos; YT2Aorg skips
  live chat until milestone A2, which archives it with author names, badges and avatars (D23).

## Consequences

- Videos already archived by tubeup users are detected and skipped.
- Porting tubeup's mapping makes the project GPL-3.0-or-later ([ADR-0008](0008-security-license-release.md)).
