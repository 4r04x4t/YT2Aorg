# Getting started

YT2Aorg is in pre-alpha. Today you can build the binary and print its version.

## Build from source

You need [Go](https://go.dev/dl/) 1.27 or newer and `make`.

```bash
make build
```

```bash
./bin/yt2aorg version
```

Example output for a local build:

```
yt2aorg dev (commit none, built unknown)
```

Release builds print the release version, the git commit and the commit date.

## What comes next

The first usable release (v0.1) adds `yt2aorg setup`, `yt2aorg check` and `yt2aorg archive <url>`,
plus a self-hosted Telegram bot. Follow the [changelog](../../CHANGELOG.md) and the
[plan](../../PLAN.md).
