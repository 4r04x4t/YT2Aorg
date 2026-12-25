# Deployment

YT2Aorg can archive directly from the command line or run continuously through `yt2aorg serve`.
The self-hosted profile has a SQLite queue, a web interface, a Telegram bot, watched channels, live recording and
native service definitions.

## Implemented

| Target | What it does |
|---|---|
| [One command](install-script.md#one-command) (`get.sh`) on Linux, macOS, FreeBSD | Installs missing system packages, gets the newest release or builds the program from source, and hands over to `install.sh` |
| [Install script](install-script.md#what-the-other-scripts-do) (`install.sh`, `install.ps1`) on Linux, macOS, FreeBSD, Windows | Downloads a release archive and verifies its SHA-256 checksum, or takes a program built from source; installs it, then runs `yt2aorg setup` (yt-dlp, Deno, keys) unless told not to |
| [Self-hosted server](server.md) on systemd, OpenRC, FreeBSD `rc.d`, launchd and Windows SCM | Installs and starts `yt2aorg serve` with an owner-only state directory and restart policy |
| [Looking after a server](server-care.md) ([magyarul](server-care.hu.md)) on Linux | Installs from a folder without a release, moves an old server, backs up before an update, goes back, makes a file for developers without secrets, and removes everything |
| [Google Colab notebook](colab.md), English and Hungarian | Archives smaller lists from the browser, on a computer that Google lends for a few hours. Installs YT2Aorg with `get.sh`, takes the keys from Colab Secrets, shows a plan first, and goes on after a lost session |
| [Upgrading a server](upgrade.md) ([magyarul](upgrade.hu.md)) | From a server that runs an older version to this one: backup, order, going back |
| Release archives (GoReleaser) | `tar.gz` for Linux, macOS and FreeBSD, `zip` for Windows, amd64 and arm64, with `checksums.txt` |

**No release has been published yet.** Until then `get.sh` builds the program from source; on Windows
build it [yourself](install-script.md#from-source). `install.sh` and `install.ps1` say so when they
find no release. To test the release archives themselves, build them with
`goreleaser release --snapshot --clean --skip=publish` (as CI does) and point the script at `dist/`
with `YT2AORG_DOWNLOAD_URL` and `--version`.

## Publishing a release (owner)

Pushing a tag such as `v0.1.1` publishes a release: the
[release workflow](../../.github/workflows/release.yml) builds the archives with GoReleaser and uses
the version's section of `CHANGELOG.md` as release notes. Nothing else publishes anything.

The tag `v0.1.0` exists without a release: its workflow stopped because `CHANGELOG.md` had no
section for it. Leave that tag alone, because Go's module proxy may already serve it, and start with
the next version.

1. **Decide that `main` is ready.** CI is green on it and the
   [owner verification](server.md#m1-release-verification-owner) is done.
2. **Prepare the changelog** in a pull request. Below `## [Unreleased]`, which stays and becomes
   empty, add `## [0.1.1] - YYYY-MM-DD` with today's date and move the entries under it. Take out the
   sentence that says that no version has been released. Update the links at the end of the file:

   ```markdown
   [Unreleased]: https://github.com/4r04x4t/YT2Aorg/compare/v0.1.1...HEAD
   [0.1.1]: https://github.com/4r04x4t/YT2Aorg/releases/tag/v0.1.1
   ```

3. **Check the merged commit.** This publishes nothing:

   ```bash
   git switch main
   git pull --ff-only --tags
   make release-check VERSION=0.1.1
   ```

   It fails with the reason when the version is not `x.y.z` (a suffix such as `-rc.1` makes a
   prerelease), when files are uncommitted or untracked, when the tag names another commit, or when
   the changelog has no dated section with notes. List private files that should stay untracked in
   `.git/info/exclude`. On success it prints the release notes; read them.
4. **Tag and push.** This is the step that publishes:

   ```bash
   git tag -a v0.1.1 -m "v0.1.1"
   git push origin v0.1.1
   ```

5. **Follow the workflow** (`gh run watch`, or the Actions page). It repeats the check before it
   builds, and stops there without publishing when something is wrong.
6. **Try it as a user:** run the [one command](install-script.md#one-command) on a machine without
   YT2Aorg. It now takes the release by itself. Then remove the "no release yet" notes from the README,
   [Getting started](../user/getting-started.md), the [install script page](install-script.md), the
   [upgrade guide](upgrade.md) in both languages and this page.

When a release fails or is broken, fix it on `main` and publish the next version. Never move or
reuse a pushed tag: people and Go's module proxy may already have the old one.

## Planned

Each target gets its own page here when it is implemented.

| Target | Status |
|---|---|
| FreeBSD jail, systemd-nspawn | planned |
| Docker / Podman Compose | planned |
| Oracle Cloud Always Free VM | planned |
| Scaleway Serverless Jobs worker | planned |
| Azure Container Apps Jobs worker | planned |
| Telegram Serverless control plane | planned |

Background: [serverless hosting research](../research/serverless-hosting.md).
