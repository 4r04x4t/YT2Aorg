# YT2Aorg — research notes (2026-12-10)

Goal: modernize the "YouTube → Archive.org" workflow described in the 2023 Substack post
*YouTube videos backup to Archive.org (2023)* (`~/Downloads/oti_substackbackup/`).

## 1. What the 2023 article uses

| Piece | 2023 article | Status today |
|---|---|---|
| Core tool | `tubeup` (bibanon/tubeup) 2023.5.29, `yt-dlp` 2023.6.22, `internetarchive` 3.0.2 | Still maintained. Latest: tubeup **2026.5.8**, yt-dlp **2026.12.6**, internetarchive **5.13.0** |
| Install | `sudo python3 -m pip install -U pip tubeup` (system pip as root) | Blocked on modern distros (PEP 668 "externally managed"). Upstream now says `pipx install "yt-dlp[default,curl-cffi]" internetarchive tubeup` |
| Python | 3.10 (Colab, Ubuntu 20.04 focal) | tubeup dropped 3.10 (2026-10-26); yt-dlp needs **≥3.11**. Ubuntu 20.04 is EOL |
| JS for YouTube | "install PhantomJS" for nsig throttling | **Obsolete.** yt-dlp now needs **Deno** (+ `yt-dlp-ejs`) to solve YouTube JS challenges. PhantomJS is dead |
| Login | `ia configure --username=... --password=...` typed into a Colab cell | Leaks the password into notebook history. Use S3 keys or `IA_ACCESS_KEY_ID` / `IA_SECRET_ACCESS_KEY` env vars (supported by internetarchive 5.x) |
| Docker | `etnguyen03/tubeup` image | **This is the obsolete repo** — see §2 |
| Channel URLs | `https://www.youtube.com/@handle/videos` | Still correct; `/c/<name>` legacy URLs should be avoided |
| Blocking | not mentioned | YouTube "Sign in to confirm you're not a bot" / HTTP 403 on datacenter IPs (VPS, Colab, GitHub runners). Needs cookies + matching user-agent, sometimes `player_client` extractor-args (tubeup issue #378) |
| Etiquette | not mentioned | tubeup README: dumping whole channels into *Community Video* (`opensource_movies`) is "abusive and may get your account locked" — ask IA collections staff first |

## 2. Obsolete repo: `etnguyen03/docker-tubeup`

https://github.com/etnguyen03/docker-tubeup — linked from the article and from tubeup's own README.
Last commit 2025-10-02 (dependency bump only); 12 stars; Dependabot PRs from 2023 still open.

Problems found in the source:

1. **No Deno** in the image → YouTube downloads degrade/fail with current yt-dlp.
2. **Pinned yt-dlp 2025.9.26** — over a year old; YouTube breaks old yt-dlp within weeks.
3. **`tubeup $1` in `docker-entrypoint.sh`** passes only the first argument. The README's own
   `--cookies /cookies.txt` example is silently dropped, as are `--metadata`, `--proxy`, etc.
4. Credentials injected with `sed -i "s/s3_access/$S3ACCESS/g"` — breaks if a key contains `/` or `&`,
   and writes the secret to a file inside the container. Not needed: internetarchive reads env vars now.
5. `FROM python:alpine` (floating tag, musl) + `build-base` compile step; runs as **root**.
6. No volume for `~/.tubeup/downloads` → a container crash loses partial downloads; no `.ytdlarchive`
   persistence, so `--use-download-archive` is useless across runs.
7. CI uses `actions/checkout@v2`, `docker/*-action@v1/v2` (Node 12/16, deprecated) and builds 7
   architectures for every push.

## 3. Reference repo: `tehghosta/auto-youtoube-stream-archiver`

https://github.com/tehghosta/auto-youtoube-stream-archiver — single GitHub Actions workflow, last
commit 2022-10-31, no license.

How it works: cron every 30 min → if a cached VOD exists, upload it with raw `curl` to IA-S3, then
wipe the Actions cache; otherwise `yt-dlp https://www.youtube.com/c/$channelid/live --live-from-start`
and let the cache keep the file for the next run.

Good idea worth keeping: **serverless, scheduled, unattended** archiving of a channel's livestreams.

Problems:

1. `actions/cache@v3.0.8` — GitHub retired the old cache service (Feb 2025); this version fails.
   `actions/github-script@v6` runs on Node 16 (deprecated).
2. Uploads over **`http://`** with `authorization: LOW key:secret` — credentials sent in cleartext.
3. Uploads only the video file: no metadata, title, description, thumbnail, info.json; item
   identifier = the bucket name you hard-code, so every stream lands in the same item.
4. `/c/<channelid>/live` is a legacy URL form; should be `/@handle/live` or `/channel/UC…/live`.
5. Uses `--live-from-start`, which tubeup maintainers call experimental/unsuitable for archival.
6. No Deno, no cookies → GitHub runner IPs are routinely bot-blocked by YouTube.
7. Platform limits: 6 h job timeout, ~14 GB runner disk, 10 GB cache per repo, scheduled workflows
   auto-disable after 60 days of repo inactivity. Long streams don't fit.
8. Typo in repo name ("youtoube"); no license → can't legally fork/reuse code as-is.

## 4. Modernization direction (proposal)

One repo, three layers:

1. **Container image** (replaces docker-tubeup): `python:3.13-slim` (glibc) + ffmpeg + Deno +
   `yt-dlp[default,curl-cffi]` + `internetarchive` + `tubeup`; non-root user; creds via
   `IA_ACCESS_KEY_ID` / `IA_SECRET_ACCESS_KEY`; entrypoint passes **all** args (`exec tubeup "$@"`);
   volumes for downloads, download-archive, cookies; yt-dlp upgraded at build time (weekly rebuild).
2. **Watcher** (replaces the stream-archiver's cron idea, but self-hosted): a `channels.yml` list →
   periodic job (compose + cron/systemd timer) that archives new uploads with `--use-download-archive`
   and picks up **finished** livestream VODs (not `--live-from-start`), with per-channel collection /
   metadata, disk-space guard, and cleanup after verified upload.
3. **Optional GitHub Actions workflow** for single videos / small playlists on demand (modern action
   versions, secrets for IA keys + cookies, HTTPS, proper `tubeup`/`ia upload` metadata).

Plus: updated guide (replacement for the 2023 article): pipx install, Deno, cookies, IA etiquette,
Colab notes on Python ≥3.11.
