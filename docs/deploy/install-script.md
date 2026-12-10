# Install script

The install scripts download a yt2aorg release, verify its SHA-256 checksum against the release's
`checksums.txt`, and install the binary. They never run anything they have not verified.

## Linux, macOS, FreeBSD

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/install.sh -o install.sh
```

Read the script, then run it:

```bash
sh install.sh
```

| Option | Meaning |
|---|---|
| `--version vX.Y.Z` | Install a specific release (default: latest) |
| `--bin-dir DIR` | Install directory (default: `/usr/local/bin` as root, otherwise `~/.local/bin`) |
| `--no-setup` | Do not start the guided `yt2aorg setup` afterwards |
| `--dry-run` | Print what would happen |
| `--uninstall` | Remove the binary (configuration and data stay) |

Requirements: `curl` or `wget`, `tar`, and one of `sha256sum`, `shasum` or `sha256`.
Supported: amd64 and arm64.

## Windows

```powershell
Invoke-WebRequest https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/install.ps1 -OutFile install.ps1
```

```powershell
powershell -ExecutionPolicy Bypass -File install.ps1
```

Options: `-Version`, `-BinDir` (default `%LOCALAPPDATA%\Programs\yt2aorg`, added to your user
`PATH`), `-NoSetup`, `-DryRun`, `-Uninstall`.

## Environment variables

| Variable | Meaning |
|---|---|
| `YT2AORG_VERSION` | Same as `--version` / `-Version` |
| `YT2AORG_BIN_DIR` | Same as `--bin-dir` / `-BinDir` |
| `YT2AORG_DOWNLOAD_URL` | Base URL (or `file://` directory) holding the release files; requires a version. Used for mirrors, offline installs and CI |

## After installing

When the installed version has the `setup` command, the script starts it: it installs yt-dlp and
Deno, checks ffmpeg, and asks for your Internet Archive keys without echoing them. Until the first
release that includes `setup`, the script only installs the binary.

Service installation (systemd, OpenRC, FreeBSD `rc.d`, launchd, Windows service) is added together
with `yt2aorg serve`.
