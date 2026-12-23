# YT2Aorg

Archive online videos to the [Internet Archive](https://archive.org) with full metadata.

YT2Aorg downloads videos from any site [yt-dlp](https://github.com/yt-dlp/yt-dlp) supports
(YouTube first) and uploads each one to archive.org as soon as it is downloaded, in the same item
format as [tubeup](https://github.com/bibanon/tubeup). It is a modern replacement for the
tubeup + docker-tubeup workflow: one Go binary, a Telegram bot, a web dashboard, channel watching,
live-stream recording, and deployment on any 24/7 computer or fully serverless.

> **Status: pre-alpha, no release yet.** The installer builds it from source for now. The command
> line, the self-hosted server with its job queue, the Telegram bot, the channel watcher and the live
> recorder exist; the web dashboard is planned.
> See the [plan](PLAN.md) for what is being built and in which order.

## Quick start

One command installs everything on Linux, macOS and FreeBSD:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sh
```

To run it around the clock as a background service (on macOS, write `sh` instead of `sudo sh`):

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sudo sh -s -- --service
```

The script first shows what it will do and asks. It installs missing system packages such as ffmpeg,
gets the program, yt-dlp and Deno, and asks for the keys of your
[Internet Archive](https://archive.org) account. While there is no release, it builds the program from
source, which takes 5 to 15 minutes on a small server. Piping a script into a shell means trusting
this repository; you can also
[download it, read it and then run it](docs/deploy/install-script.md#read-the-script-first).

Try it without uploading anything:

```bash
yt2aorg archive --dry-run "https://www.youtube.com/watch?v=WhWc3b3KhnY"
```

[Getting started](docs/user/getting-started.md) explains every step, Windows, installing with Go, and
how to run the server, the bot and the channel watcher as a service.

## Roadmap

| Release | Contents |
|---|---|
| v0.1 | CLI (`archive`, `setup`, `check`), self-hosted server with Telegram bot, install script |
| v0.2 | Channel observer, automatic archiving, live-stream recording with live chat |
| later | Web dashboard and Telegram Mini App, serverless workers (Scaleway, Azure), Telegram Serverless control plane, jails and container install paths |

Details: [PLAN.md](PLAN.md).

## Documentation

- [Getting started](docs/user/getting-started.md)
- [Architecture](docs/architecture.md)
- [Configuration](docs/config.md)
- [Deployment](docs/deploy/README.md)
- [Architecture decision records](docs/adr/README.md)
- [Research notes](docs/research/)
- [Changelog](CHANGELOG.md)
- [Contributing](CONTRIBUTING.md)

## Please archive responsibly

- Uploading whole channels into the Internet Archive's *Community Video* collection is treated as
  abuse and can get an account locked. Ask the archive's collections staff for a collection first.
- Only upload content you are allowed to share. Paywalled (members-only) content is never
  published automatically.

## License

[GPL-3.0-or-later](LICENSE). YT2Aorg follows tubeup's item format and ports parts of its metadata
mapping; tubeup is GPL-3.0 licensed.
