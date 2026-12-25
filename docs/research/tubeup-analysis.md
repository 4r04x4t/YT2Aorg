# Research: tubeup source analysis

Date: 2026-12-10 · Source: https://github.com/bibanon/tubeup at commit `479fc11` (2026-10-26),
release 2026.5.8, GPL-3.0 · Input for [PLAN.md](../../PLAN.md) decisions D7, D31, D32

tubeup is the tool the 2023 article uses and the format YT2Aorg must stay compatible with. It is
still maintained (525 stars, 6 open issues). This page records exactly what it does, read from
`tubeup/TubeUp.py`, `tubeup/utils.py` and `tubeup/__main__.py`.

## 1. Requirements and CLI

- Python ≥ 3.11 (3.10 dropped 2026-10-26), installed with `pipx`; needs `ffmpeg` and **Deno**.
- `tubeup <url>... [--metadata=<key:value>...] [--cookies=<file>] [--proxy <p>] [--username/--password]`
  `[--use-download-archive] [--output <tmpl>] [--dir <dir>] [--ignore-existing-item] [--quiet] [--debug]`
- Credentials from the `internetarchive` config file (`ia configure`).

## 2. Download behaviour (yt-dlp options)

| Option | Value |
|---|---|
| Output template | `<dir>/downloads/%(id)s.%(ext)s`, `restrictfilenames` |
| Side files | `writeinfojson`, `writedescription`, `writethumbnail`, `writesubtitles` + `allsubtitles` |
| Robustness | `retries: 9001`, `fragment_retries: 9001`, `continuedl`, `ignoreerrors`, `nooverwrites`, `fixup: detect_or_warn` |
| Format | not set → yt-dlp default (best video + best audio, muxed; **no transcoding**) |
| Optional | `cookiefile`, `proxy`, `username`/`password`, `download_archive` (`<dir>/.ytdlarchive`) |

Flow for a playlist or channel: extract the full entry list first, then for each entry check the
archive and download; **uploads start only after every download has finished**. YT2Aorg changes
this to download → upload → delete per video.

## 3. "Already archived" check

`internetarchive.get_item(<identifier>).exists`, by identifier only, skipped with
`--ignore-existing-item`. Videos archived under another identifier are not detected.

## 4. Identifier

```
sanitize('%s-%s' % (info['extractor'], info.get('display_id', info['id'])))
sanitize = re.sub(r'[^\w-]', '-', identifier)
```

- Uses the lowercase `extractor` (`youtube`, `twitch:vod` → `twitch-vod`), not `extractor_key`.
- Python's `\w` matches Unicode letters, so a non-ASCII `display_id` yields a non-ASCII identifier
  (which archive.org rejects). YT2Aorg must reproduce the ASCII results exactly and handle the
  non-ASCII case explicitly (fall back to `id`).

## 5. Files uploaded

Every file whose name starts with the video basename (`<id>.*`): the video, `.info.json`,
`.description`, thumbnail, subtitles, `.annotations.xml`, live chat. Before upload tubeup:

- aborts if partial files exist (`*.part`, `*.ytdl`, `*.temp`, leftover `*.f<format>.*`);
- deletes an empty `.description` and an empty `.annotations.xml`;
- uploads with `retries=9001`, very long timeouts, and deletes local files after success.

## 6. Metadata mapping

| IA field | Value |
|---|---|
| `mediatype` | `audio` if the URL leads to the default collection `opensource_audio` (soundcloud.com), else `movies`; another collection given with `--metadata` does not change it |
| `collection` | `opensource_audio` for `soundcloud.com`, else `opensource_movies`; overridable with `--metadata=collection:…` |
| `title` | `title` |
| `creator` | TwitchClips: `creator`; else `uploader`; else `uploader_url`; else `tubeup.py` |
| `description` | `description` with newlines replaced by `<br>`; `null` → empty |
| `date` / `year` | `upload_date` as `YYYY-MM-DD` / first four digits; today if missing |
| `subject` | `<extractor_key>;video;` + categories + tags, each followed by `;`, whole string trimmed tag by tag to ≤ 255 bytes |
| `originalurl` | `webpage_url` |
| `licenseurl` | from the `license` string via a fixed table of seven Creative Commons names; else empty |
| `channel` | `uploader_url`, else `channel_url` |
| `scanner` | `TubeUp Video Stream Mirroring Application <version>` |

Custom `--metadata` pairs are merged last and can override any field.

## 7. Known gaps (open issues) that YT2Aorg should fix

| Issue | Problem | YT2Aorg |
|---|---|---|
| #192 | `info.json` contains the downloader's **IP address** in the temporary media URLs (`ip=` query parameter) and is uploaded publicly | Scrub before upload (D32) |
| #378 | HTTP 403 from YouTube; workaround is cookies + matching user agent + `player_client` extractor args | Cookie sessions and per-session user agent (D25) |
| #279 | No safety net when essential metadata is missing (e.g. Twitch has no channel) | Validate required fields; park the job instead of uploading a poor item |
| #364 | Instagram/TikTok titles are just `Video by <user>` | Per-site title rules, opt-in so default stays tubeup-compatible |
| README | Live streams are explicitly unsupported | Live recording is a core feature (D20) |
| README | Dockerized version is a third-party repo that is now broken | Own images and install paths |

## 8. Reusable assets

- Test fixtures under `tests/test_tubeup_files/` (`info.json` variants: no date, no tags, no
  uploader, null description) → basis for YT2Aorg's golden compatibility tests (GPL-3.0, same
  license family as this project).
- 27 unit tests describing the expected metadata for those fixtures.
