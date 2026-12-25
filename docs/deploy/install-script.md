# Install scripts

| Script | For whom |
|---|---|
| [`get.sh`](#one-command) | Everybody on Linux, macOS and FreeBSD: one command installs everything |
| [`install.sh`](#linux-macos-freebsd) | You have a release or your own build and want to place only that; `get.sh` uses it too |
| [`install.ps1`](#windows) | Windows |

## One command

For yourself:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sh
```

As a background service on Linux (systemd or OpenRC) and FreeBSD; on macOS write `sh` instead of
`sudo sh`:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sudo sh -s -- --service
```

Without `curl`, use `wget -qO- URL | sh`, or `fetch -o - URL | sh` on FreeBSD.

The script first looks up which version there is; for that it downloads the source (about 0.5 MB) into
a private temporary directory. Then it shows its plan and asks once before it installs or changes
anything. After that it:

1. **Installs missing system packages** with apt-get, dnf, apk, pacman, zypper, pkg or Homebrew:
   ffmpeg, and tar, gzip, curl and ca-certificates if they are not there; on Alpine and FreeBSD also
   Deno, on FreeBSD also Python. It never removes packages and does not upgrade others, except where
   the package manager needs a newer library for a new package. When another program is installing
   packages, it waits up to 10 minutes in all. Without administrator rights it prints the command for you
   and goes on where it can.
2. **Gets the program.** If there is a published release, `install.sh` of that release downloads and
   verifies it. If not, the script downloads the source of `main` and builds it, with an installed Go
   that is new enough or with the current Go from <https://go.dev/dl/>, whose SHA-256 checksum it
   verifies. Go, its caches and the source are in a private temporary directory, usually below
   `/var/tmp`, and are removed at the end, after an error and after Ctrl+C.
3. **Runs `install.sh`** of the same source: it places the program, sets up the service and starts
   the guided setup (see [After installing](#after-installing)).
4. **Shows a summary:** the version, what is still missing, and how to start, update and remove it.

A build needs 1.5 GB of free disk space and 900 MB of free memory including swap, and takes 5 to 15
minutes on a small server. It downloads about 130 MB. Supported: amd64 and arm64.

| Option | Meaning |
|---|---|
| `--service` | Also install and start the background service |
| `--yes` | Accept the plan and ask nothing. Needed without a terminal. Setup then does not ask for your archive.org keys either; the summary shows the command to enter them |
| `--dry-run` | Show the plan, and what would stop the real run, and change nothing |
| `--bin-dir DIR` | Install directory (default: `/usr/local/bin` as root, otherwise `~/.local/bin`) |
| `--no-setup` | Do not install yt-dlp and Deno and do not ask for keys |
| `--version vX.Y.Z` | Install this published release |
| `--ref REF` | Build this branch, tag or commit from source, even when there is a release. It must not be older than this script |
| `--source DIR` | Build the source tree in `DIR`, for example your checkout |
| `--bundle DIR` | Install the release in the folder `DIR`, without GitHub. The `get.sh` in a [server bundle](server-care.md#install-from-a-folder) does this by itself |
| `--take-over PATH` | With `--service`: continue with the jobs and channels of an [old server](server-care.md#move-from-an-old-server) |
| `--wait` | Before a restart, wait for the end of an upload or a recording |
| `--interrupt` | Cut it off instead. Without `--wait` and `--interrupt` the installer asks; without a terminal it stops and changes nothing |
| `--uninstall` | Remove the program and its service |
| `--logs` | Service on Linux: make a [file for developers](server-care.md#logs-for-the-developers), without keys and names |
| `--rollback` | Service on Linux: [go back](server-care.md#go-back-to-the-version-before) to the version before the last update |
| `--remove-everything` | Service on Linux: [delete it with all its data](server-care.md#delete-everything) |

Write options after `sh -s --`. The exit status is 0 when the program was installed, also when keys are
still missing, and 1 after an error, also when a completely configured server stops right after its
start.

**Your keys.** Do not write keys into the command. The script does not pass `IA_ACCESS_KEY_ID`,
`IA_SECRET_ACCESS_KEY` and `YT2AORG_TELEGRAM_TOKEN` from your environment to any program it starts.

**Update** by running the same command again. It keeps settings, keys, queue and downloads, updates
yt-dlp and Deno, and builds only when the source has changed. A new program that does not start on your
computer never replaces the old one.

With the rights that installed the service, the command also updates the service, even without
`--service`. A new version restarts the server, which interrupts running downloads and live recordings;
the plan says so before it asks. While an upload or a recording runs, the installer stops first and asks
whether to wait for its end. Before anything is replaced it saves the job list, the old program and the settings, see
[Update](server-care.md#update). When only yt-dlp and Deno are updated, a running server goes on
without a restart and uses them from the next video. Without those rights it updates only your own
program and tells you that the service was left alone.

**Remove** it with the option `--uninstall`, with `sudo` if you installed it that way, and with the
same `--bin-dir` if you used one. The summary after the installation shows the exact command:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sudo sh -s -- --uninstall
```

When there is nothing to remove in that place, the script says so and ends with status 1. Your data
stays, and the script says where it is. ffmpeg and other system packages stay too, and so
does the system account `yt2aorg` of the service.

### Read the script first

Piping a script into a shell means that you trust this repository, GitHub and the connection to it:
the script runs with your rights, or with administrator rights after `sudo`. The source it builds
comes from GitHub over HTTPS; there is no separate signature to check. If you prefer to look first,
download it, read it and then run it:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh -o get.sh
less get.sh
sh get.sh --dry-run
sh get.sh
```

`get.sh` fetches the rest of the same repository, above all `deploy/install.sh`. To run only code you
have read, use a checkout: `sh deploy/get.sh --source .`. The build still downloads the Go modules that
`go.sum` lists by checksum.

### When it stops

| Message | What to do |
|---|---|
| `there is no terminal to ask you on` | Add `--yes`, for example in a script or with `ssh host 'command'` |
| `this account cannot manage the service` | Linux, FreeBSD: use `sudo sh -s -- --service`. macOS: leave out `sudo` |
| `there is no yt2aorg in ...` | The program is in another directory: add `--bin-dir DIR`, or use `sudo` when an administrator installed it |
| `is not a YT2Aorg source tree, or it is older than this script` | Choose a newer branch, tag or commit with `--ref` |
| `the new yt2aorg does not start on this computer` | Nothing was replaced. The line above names the reason. Wait for a fix, or choose another version with `--ref` |
| `stopped, so that nothing is cut off` | An upload or a recording runs. Nothing is lost and nothing goes on by itself: repeat the command later, or add `--wait` |
| `the backup of the job list failed` | Nothing was replaced. The line above names the reason, often a full disk |
| `but the server stops` | Read the last messages of the server above it, then see [Commands for the service](#commands-for-the-service) |
| `refuses more requests ... (rate limit)` | GitHub counts requests per address. Wait an hour, or add `--ref main` |
| `the download from ... failed` | Check the connection, DNS, the clock and the proxy (`https_proxy`), then repeat the command |
| `building needs ... free disk space` | Free some space, or point to a larger disk: `curl -fsSL URL \| TMPDIR=/data/tmp sh`. A directory in memory (tmpfs) or one that forbids programs (`noexec`) is not used |
| `building needs ... free memory` | Stop other programs or add swap space |
| `does not match its published SHA-256 checksum` | Repeat it. If it happens again, something between you and go.dev changes downloads |
| `ffmpeg-free is not installed` on RHEL, AlmaLinux or Rocky Linux | These systems do not ship ffmpeg. Enable the EPEL repository with `dnf install epel-release && crb enable`, then `dnf install ffmpeg-free` |

The build uses `GOPROXY` and the other Go variables that say where modules come from. It ignores all
other Go variables, such as `GOFLAGS` or `GOAMD64`, and the settings saved with `go env -w`.

## What the other scripts do

`install.sh` and `install.ps1` download a yt2aorg release, verify its SHA-256 checksum against the
release's `checksums.txt`, and install the binary. They never run a download they have not verified.
With `--binary` / `-Binary` they install a program you built yourself instead.

> **No release has been published yet.** Until then these two scripts stop without changing anything
> and print how to [build from source](#from-source). On Linux, macOS and FreeBSD, `get.sh` does that
> for you.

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
| `--take-over PATH`, `--wait`, `--interrupt`, `--logs`, `--rollback`, `--remove-everything` | As for `get.sh`, see [Looking after a server](server-care.md) |
| `--dry-run` | Print what would happen |
| `--uninstall` | Remove the binary (configuration and data stay) |
| `--check` | Show what the installed program still lacks; with `--service`, as the service's account with its keys and tools. Exit status: 0 ready, 3 something is missing, 1 any other error, for example a configured server that does not run |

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
keys. It starts all the same and waits: its [web interface](../user/web-interface.md) shows what is missing
and takes the keys, and the queue starts by itself once the setup is complete. `sudo yt2aorg web login`
prints the link to it. The scripts also print the command that finishes the setup in a terminal; on Windows,
run the installer again in an elevated console. With `web.enabled: false` in `config.yaml` the server stops
instead and is started again every 10 seconds (on Windows after 10, 30 and then every 60 seconds) until the
setup is complete.

After the start, the installer watches the server for 15 seconds, on Windows only when setup finished.
It ends with an error if everything is configured but the server stops, for example because a newer
version has already changed the job database. A mistake in the `config.yaml` of the service home is
shown as a failed check; on Windows it ends the installer with an error, too.
[Commands for the service](#commands-for-the-service) shows how to see the reason.

**Updating.** First read [Upgrading a server](upgrade.md) when the installed version is older than this page: no
upload may be running. Run the installer with `--service` / `-Service` again. It replaces the program only
after the download is verified, updates yt-dlp and Deno, and restarts the service. The restart
interrupts running downloads and live recordings, so choose a quiet moment. On Linux, macOS and
FreeBSD, `install.sh` leaves a running server alone when the program, the service definition and the
keys are still the same. Repeat it when a site stops working: yt-dlp needs updates often.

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

On Linux the installer leaves the command `yt2aorg-server` on the server, for logs, a way back and a complete
removal: [Looking after a server](server-care.md).

Use `--service` / `-Service` again with `--uninstall` / `-Uninstall` to remove the service definition.
Service data is not deleted.

### Commands for the service

`check`, `jobs`, `channels`, `sessions` and `private` work on the home of the account that runs them. Only
`sudo yt2aorg web login` finds the service by itself. To reach the service,
give them its home and, on Linux and FreeBSD, its account. When the server does not start, `check`
finds missing tools and keys. For any other reason see its log: `sudo journalctl -u yt2aorg` with
systemd, `/var/log/yt2aorg.log` on FreeBSD, `~/Library/Logs/yt2aorg.log` on macOS.

Linux:

```bash
sudo runuser -u yt2aorg -- /bin/sh -c "cd / && env HOME=/var/lib/yt2aorg YT2AORG_HOME=/var/lib/yt2aorg IA_CONFIG_FILE=/var/lib/yt2aorg/ia.ini /usr/local/bin/yt2aorg check"
```

On Alpine, write `su yt2aorg -s /bin/sh -c` instead of `sudo runuser -u yt2aorg -- /bin/sh -c`, as
root. FreeBSD, as root:

```bash
su -m yt2aorg -c "cd / && env HOME=/var/db/yt2aorg YT2AORG_HOME=/var/db/yt2aorg IA_CONFIG_FILE=/var/db/yt2aorg/ia.ini /usr/local/bin/yt2aorg check"
```

Replace `check` with, for example, `jobs list` or `channels list`. A `cookies.txt` for `sessions add` has to be handed over
through standard input, see [Videos that need a login](../user/login-sessions.md#2-give-it-to-yt2aorg).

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
