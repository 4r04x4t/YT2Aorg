# YT2Aorg

Archive online videos to the [Internet Archive](https://archive.org) with full metadata.

YT2Aorg downloads videos from any site [yt-dlp](https://github.com/yt-dlp/yt-dlp) supports
(YouTube first) and uploads each one to archive.org as soon as it is downloaded, in the same item
format as [tubeup](https://github.com/bibanon/tubeup). It is a modern replacement for the
tubeup + docker-tubeup workflow: one Go binary, a Telegram bot, a web dashboard, channel watching,
live-stream recording, and deployment on any 24/7 computer or fully serverless.

> **Status: pre-alpha.** The command line (`archive`, `check`, `setup`) works; the Telegram bot,
> dashboard and channel watcher are next.
> See the [plan](PLAN.md) for what is being built and in which order.

## Build and run

Requires [Go](https://go.dev/dl/) 1.27 or newer.

```bash
make build
```

```bash
./bin/yt2aorg version
```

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
