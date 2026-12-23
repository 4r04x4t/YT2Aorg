# Install script

The install scripts download a yt2aorg release, verify its SHA-256 checksum against the release's
`checksums.txt`, and install the binary. They never run a download they have not verified. With
`--binary` / `-Binary` they install a program you built yourself instead.

> **No release has been published yet.** Until then the scripts stop without changing anything and
> print how to [build from source](#from-source), which works today.

## From source

You need Git and [Go](https://go.dev/dl/) 1.27 or newer:

```bash
git clone https://github.com/4r04x4t/YT2Aorg.git
cd YT2Aorg
```

| System | Build | Install for yourself | Install as a service |
|---|---|---|---|
| Linux, FreeBSD | `go build -o bin/yt2aorg ./cmd/yt2aorg` | `sh deploy/install.sh --binary bin/yt2aorg` | `sudo sh deploy/install.sh --binary bin/yt2aorg --service` |
| macOS | `go build -o bin/yt2aorg ./cmd/yt2aorg` | `sh deploy/install.sh --binary bin/yt2aorg` | `sh deploy/install.sh --binary bin/yt2aorg --service` |
| Windows | `go build -o bin\yt2aorg.exe ./cmd/yt2aorg` | `powershell -ExecutionPolicy Bypass -File deploy\install.ps1 -Binary bin\yt2aorg.exe` | the same with `-Service`, in an elevated PowerShell |

`make build` does the same as the first two lines. Build as yourself, not with `sudo`. To update, run `git pull`, build and install again.

The command line alone needs no script:
`go install github.com/4r04x4t/YT2Aorg/cmd/yt2aorg@main` (see
[Getting started](../user/getting-started.md)).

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
| `--binary FILE` | Install a program built from source instead of a release; with `--service`, run the script inside the checkout |
| `--bin-dir DIR` | Install directory (default: `/usr/local/bin` as root, otherwise `~/.local/bin`) |
| `--no-setup` | Do not start `yt2aorg setup` afterwards (see [After installing](#after-installing)) |
| `--service` | Install and start the native systemd, OpenRC, FreeBSD `rc.d` or launchd service |
| `--dry-run` | Print what would happen |
| `--uninstall` | Remove the binary (configuration and data stay) |

Requirements for a release: `curl` or `wget`, `tar`, and one of `sha256sum`, `shasum` or `sha256`.
Supported: amd64 and arm64. Exit status: 0 installed, 3 no published release found (GitHub answered
"404 Not Found"), 1 any other error, for example no network.

## Windows

```powershell
Invoke-WebRequest https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/install.ps1 -OutFile install.ps1
```

```powershell
powershell -ExecutionPolicy Bypass -File install.ps1
```

Options: `-Version`, `-Binary`, `-BinDir` (default `%LOCALAPPDATA%\Programs\yt2aorg`, with
`-Service` `%ProgramFiles%\YT2Aorg`; added to your user `PATH`), `-NoSetup`, `-Service`, `-DryRun`,
`-Uninstall`.

## Environment variables

| Variable | Meaning |
|---|---|
| `YT2AORG_HOME` | Windows service only: its home (default `%ProgramData%\YT2Aorg`) |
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
prints the command that finishes it and still exits with status 0: the binary is installed.
A failed download or checksum still fails the install.

## Service installation

`--service` and `-Service` create and start the native service after installation and run setup for
it, with the service's home selected. Unix installations require root except for the current-user
macOS LaunchAgent; Windows requires an elevated PowerShell prompt. The script checks this and the
service manager before it downloads or changes anything. See the [server guide](server.md) for
paths, control commands, permissions and webhook setup.

If setup did not finish, for example because the installer ran without a terminal, the server has no
keys. It then stops and is started again every 10 seconds (on Windows after 10, 30 and then every
60 seconds), so it begins to work by itself once the setup is complete. The scripts print the command
that finishes it; on Windows, run the installer again in an elevated console.

When setup finished, the Windows installer watches the service for 15 seconds and ends with an error
if the server stops, for example because `config.yaml` in the service home has a mistake.
[Commands for the service](#commands-for-the-service) shows how to see the reason.

**Updating.** Run the installer with `--service` / `-Service` again. It replaces the program only
after the download is verified, updates yt-dlp and Deno, and restarts the service. The restart
interrupts running downloads and live recordings, so choose a quiet moment. Repeat it when a site
stops working: yt-dlp needs updates often.

**Files you add** to the service home as root, such as `telegram-token`, must belong to the service
account: `sudo chown yt2aorg:yt2aorg FILE`. The installer names files that do not, and never changes
owners inside that directory itself: a service that was taken over could have placed a link to a
system file there.

**Windows tools.** `yt2aorg setup` runs elevated here, so it puts yt-dlp and Deno into
`%ProgramFiles%\YT2Aorg\tools\bin`, which only administrators can change, and never runs programs
from the service home. Its result covers the tools and the keys; the config file and work directory
it names are not the ones of the service. Copy `ffmpeg.exe` into `tools\bin` too, unless ffmpeg is on
the `PATH` of all users. With `-BinDir`, choose a directory only administrators can write to; the
tools are then in its `tools\bin`.

**FreeBSD.** The server log is `/var/log/yt2aorg.log`, readable only by root and rotated by newsyslog.
`yt2aorg_home`, `yt2aorg_user`, `yt2aorg_group` and `yt2aorg_log` can be set in `/etc/rc.conf`. Keep
the log outside the service home, because daemon(8) opens it as root.

Use `--service` / `-Service` again with `--uninstall` / `-Uninstall` to remove the service definition.
Service data is not deleted.

### Commands for the service

`check`, `jobs` and `channels` work on the home of the account that runs them. To reach the service,
give them its home and, on Linux and FreeBSD, its account. A server that does not start says why with
`check`:

Linux:

```bash
sudo runuser -u yt2aorg -- /bin/sh -c "cd / && env HOME=/var/lib/yt2aorg YT2AORG_HOME=/var/lib/yt2aorg IA_CONFIG_FILE=/var/lib/yt2aorg/ia.ini /usr/local/bin/yt2aorg check"
```

On Alpine, write `su yt2aorg -s /bin/sh -c` instead of `sudo runuser -u yt2aorg -- /bin/sh -c`, as
root. FreeBSD, as root:

```bash
su -m yt2aorg -c "cd / && env HOME=/var/db/yt2aorg YT2AORG_HOME=/var/db/yt2aorg IA_CONFIG_FILE=/var/db/yt2aorg/ia.ini /usr/local/bin/yt2aorg check"
```

Replace `check` with, for example, `jobs list` or `channels list`.

macOS: the queue and the channels are the ones you see as yourself. Only `check` needs the
service's keys file:

```bash
IA_CONFIG_FILE="$HOME/Library/Application Support/yt2aorg/ia.ini" yt2aorg check
```

Windows, in an elevated PowerShell:

```powershell
$env:YT2AORG_HOME = "$env:ProgramData\YT2Aorg"
$env:IA_CONFIG_FILE = "$env:ProgramData\YT2Aorg\ia.ini"
$env:Path = "$env:ProgramFiles\YT2Aorg\tools\bin;$env:Path"
yt2aorg check
```

Do not run `yt2aorg setup` in this prompt, even when `check` suggests it: it would put the tools into
the service home. Run the installer again instead. Close the prompt when you are done, because every
`yt2aorg` command in it uses the service's home and keys.

This prompt has administrator rights, and yt2aorg prefers tools in the `bin` directory of its home.
Keep `%ProgramData%\YT2Aorg\bin` free of programs; the installer removes yt-dlp and Deno from it.

Do not run these commands as plain root on Linux or FreeBSD: the service may be unable to open files
that root creates in its home.
