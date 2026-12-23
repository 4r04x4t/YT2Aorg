# YT2Aorg

Archive online videos to the [Internet Archive](https://archive.org) with full metadata.

YT2Aorg downloads videos from any site [yt-dlp](https://github.com/yt-dlp/yt-dlp) supports
(YouTube first) and uploads each one to archive.org as soon as it is downloaded, in the same item
format as [tubeup](https://github.com/bibanon/tubeup). It is a modern replacement for the
tubeup + docker-tubeup workflow: one Go binary, a Telegram bot, a web dashboard, channel watching,
live-stream recording, and deployment on any 24/7 computer or fully serverless.

> **Status: pre-alpha, no release yet.** Install it from source for now. The command line, the
> self-hosted server with its job queue, the Telegram bot, the channel watcher and the live recorder
> exist; the web dashboard is planned.
> See the [plan](PLAN.md) for what is being built and in which order.

## Quick start

You need [Go](https://go.dev/dl/) 1.27 or newer, ffmpeg, and an
[Internet Archive](https://archive.org) account.

```bash
go install github.com/4r04x4t/YT2Aorg/cmd/yt2aorg@main
```

This puts `yt2aorg` into `~/go/bin` (`%USERPROFILE%\go\bin` on Windows); that directory must be on
your `PATH`. Use `@main`: `@latest` selects the old `v0.1.0` tag.

```bash
yt2aorg setup
```

```bash
yt2aorg archive --dry-run "https://www.youtube.com/watch?v=WhWc3b3KhnY"
```

[Getting started](docs/user/getting-started.md) explains every step, building from a checkout, and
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
