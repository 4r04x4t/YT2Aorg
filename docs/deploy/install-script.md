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
| `--no-setup` | Do not start `yt2aorg setup` afterwards (see [After installing](#after-installing)) |
| `--service` | Install and start the native systemd, OpenRC, FreeBSD `rc.d` or launchd service |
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
`PATH`), `-NoSetup`, `-Service`, `-DryRun`, `-Uninstall`.

## Environment variables

| Variable | Meaning |
|---|---|
| `YT2AORG_VERSION` | Same as `--version` / `-Version` |
| `YT2AORG_BIN_DIR` | Same as `--bin-dir` / `-BinDir` |
| `YT2AORG_DOWNLOAD_URL` | Base URL (or `file://` directory) holding the release files; requires a version. Used for mirrors, offline installs and CI |

## After installing

Unless you pass `--no-setup` / `-NoSetup`, the script then starts `yt2aorg setup` (when the
installed version has that command):

- **In a terminal** (standard input and output are both a terminal or console), it runs the guided
  `yt2aorg setup`: it installs yt-dlp and Deno, checks ffmpeg, and asks for your Internet Archive
  keys without echoing them.
- **Without a terminal** (piped, scripted, CI), it runs `yt2aorg setup --non-interactive
  --skip-keys`: it installs yt-dlp and Deno and runs the checks, but asks nothing and stores no keys.

If setup does not finish (for example a check fails because no keys are configured yet), the script
prints a hint to run `yt2aorg setup` again and still exits with status 0: the binary is installed.
A failed download or checksum still fails the install.

## Service installation

`--service` and `-Service` create the native service after installation and run setup with the
service home selected. Unix installations require root except for the current-user macOS
LaunchAgent; Windows requires an elevated PowerShell prompt. See the [server guide](server.md) for
paths, control commands, permissions and webhook setup.

Use `--service` / `-Service` again with `--uninstall` / `-Uninstall` to remove the service definition.
Service data is not deleted.
