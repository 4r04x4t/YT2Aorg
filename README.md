# YT2Aorg

[![Open in Colab](https://colab.research.google.com/assets/colab-badge.svg)](https://colab.research.google.com/github/4r04x4t/YT2Aorg/blob/main/deploy/colab/YT2Aorg.ipynb) English ·
[![Megnyitás a Colabban](https://colab.research.google.com/assets/colab-badge.svg)](https://colab.research.google.com/github/4r04x4t/YT2Aorg/blob/main/deploy/colab/YT2Aorg.hu.ipynb) Magyar

Archive online videos to the [Internet Archive](https://archive.org) with full metadata.

YT2Aorg downloads videos from any site [yt-dlp](https://github.com/yt-dlp/yt-dlp) supports
(YouTube first) and uploads each one to archive.org as soon as it is downloaded, in the same item
format as [tubeup](https://github.com/bibanon/tubeup). It is a modern replacement for the
tubeup + docker-tubeup workflow: one Go binary, a web interface, a Telegram bot, channel watching,
live-stream recording, and deployment on any 24/7 computer or fully serverless.

> **Status: pre-alpha, no release yet.** The installer builds it from source for now. The command
> line, the self-hosted server with its job queue, the web interface, the Telegram bot, the channel
> watcher, comments and chat replays, Twitch, login sessions and the Google Colab notebook exist. The live
> recorder is experimental: it has been tested with simulated streams only.
> See the [plan](PLAN.md) for what is being built and in which order.
>
> Do you run an older version? Read [Upgrading a server](docs/deploy/upgrade.md)
> ([magyarul](docs/deploy/upgrade.hu.md)) first.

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

Then use it in your browser: the [web interface](docs/user/web-interface.md)
([magyarul](docs/user/web-interface.hu.md)) is part of the server, and its guide begins with an empty server.

Without a computer of your own, the [Google Colab notebook](docs/deploy/colab.md) archives smaller lists
from your browser.

[Getting started](docs/user/getting-started.md) explains every step, Windows, installing with Go, and
how to run the server, the bot and the channel watcher as a service.

## Roadmap

| Release | Contents |
|---|---|
| v0.1 | CLI (`archive`, `setup`, `check`), self-hosted server with web interface and Telegram bot, install script |
| v0.2 | Channel observer, automatic archiving, live-stream recording with live chat |
| later | Telegram Mini App, serverless workers (Scaleway, Azure), Telegram Serverless control plane, jails and container install paths |

Details: [PLAN.md](PLAN.md).

## Documentation

- [Getting started](docs/user/getting-started.md)
- [Web interface](docs/user/web-interface.md) ([magyarul](docs/user/web-interface.hu.md)),
  [Telegram bot](docs/user/telegram-bot.md), [Google Colab](docs/deploy/colab.md)
- [Why it stops, and when it goes on](docs/user/why-it-stops.md) ([magyarul](docs/user/why-it-stops.hu.md))
- [Watched channels](docs/user/channels.md), [Sites](docs/user/sites.md), [Twitch](docs/user/twitch.md)
- [Comments and chat replays](docs/user/comments-and-chat.md),
  [Videos that need a login](docs/user/login-sessions.md)
- [Configuration](docs/config.md)
- [Deployment](docs/deploy/README.md), [Running a server](docs/deploy/server.md),
  [Upgrading a server](docs/deploy/upgrade.md) ([magyarul](docs/deploy/upgrade.hu.md))
- [Architecture](docs/architecture.md)
- [Architecture decision records](docs/adr/README.md)
- [Research notes](docs/research/)
- [Changelog](CHANGELOG.md)
- [Contributing](CONTRIBUTING.md)

## Please archive responsibly

- Decide where many videos go. More than one video needs a collection that you name: `test_collection`
  for a try, `opensource_movies` for public videos that are meant to stay, or your own, which
  archive.org creates for users with at least 50 items
  ([more](docs/user/getting-started.md#choosing-a-collection)).
- Only upload content you are allowed to share. Paywalled (members-only) content is skipped, unless an
  administrator confirms per channel that they own it or have the creator's permission.

## License

[GPL-3.0-or-later](LICENSE). YT2Aorg follows tubeup's item format and ports parts of its metadata
mapping; tubeup is GPL-3.0 licensed.
