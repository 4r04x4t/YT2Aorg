# Deployment

YT2Aorg is a command-line program today: you install the `yt2aorg` binary and run
`yt2aorg archive` yourself. There is no long-running service (`yt2aorg serve`), bot, dashboard or
scheduler yet, so nothing runs in the background.

## Implemented

| Target | What it does |
|---|---|
| [Install script](install-script.md) (`install.sh`, `install.ps1`) on Linux, macOS, FreeBSD, Windows | Downloads a release archive, verifies its SHA-256 checksum, installs the binary, then runs `yt2aorg setup` (yt-dlp, Deno, keys) unless told not to |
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
| Service install from the install script (systemd, OpenRC, FreeBSD `rc.d`, launchd, Windows service) | planned, together with `yt2aorg serve` |
| FreeBSD jail, systemd-nspawn, hardened systemd unit | planned |
| Docker / Podman Compose | planned |
| Oracle Cloud Always Free VM | planned |
| Scaleway Serverless Jobs worker | planned |
| Azure Container Apps Jobs worker | planned |
| Telegram Serverless control plane | planned |

Background: [serverless hosting research](../research/serverless-hosting.md).
