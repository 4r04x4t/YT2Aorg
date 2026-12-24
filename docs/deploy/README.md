# Deployment

YT2Aorg can archive directly from the command line or run continuously through `yt2aorg serve`.
The self-hosted profile has a SQLite queue, Telegram bot, job commands and native service
definitions.

## Implemented

| Target | What it does |
|---|---|
| [Install script](install-script.md) (`install.sh`, `install.ps1`) on Linux, macOS, FreeBSD, Windows | Downloads a release archive, verifies its SHA-256 checksum, installs the binary, then runs `yt2aorg setup` (yt-dlp, Deno, keys) unless told not to |
| [Self-hosted server](server.md) on systemd, OpenRC, FreeBSD `rc.d`, launchd and Windows SCM | Installs and starts `yt2aorg serve` with an owner-only state directory and restart policy |
| [Google Colab notebook](../../deploy/colab/YT2Aorg.ipynb) | Installs YT2Aorg on a temporary Colab machine with the install script, loads the keys from Colab Secrets, runs `check` and `archive` |
| Release archives (GoReleaser) | `tar.gz` for Linux, macOS and FreeBSD, `zip` for Windows, amd64 and arm64, with `checksums.txt` |

No release has been published yet. Until then the install script without `--version` and the Colab
notebook have nothing to download; build the archives yourself with
`goreleaser release --snapshot --clean --skip=publish` (as CI does) and point the script at `dist/`
with `YT2AORG_DOWNLOAD_URL` and `--version` (see [install script](install-script.md)).

## Planned

Each target gets its own page here when it is implemented.

| Target | Status |
|---|---|
| FreeBSD jail, systemd-nspawn, hardened systemd unit | planned |
| Docker / Podman Compose | planned |
| Oracle Cloud Always Free VM | planned |
| Scaleway Serverless Jobs worker | planned |
| Azure Container Apps Jobs worker | planned |
| Telegram Serverless control plane | planned |

Background: [serverless hosting research](../research/serverless-hosting.md).
