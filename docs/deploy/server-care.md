# Looking after a server

[Magyarul](server-care.hu.md)

For a server on Linux where the installer has set up the service. How to install one from the internet is on the page
[Install scripts](install-script.md#one-command). The installer leaves the command `yt2aorg-server` on the server. It needs
root, so put `sudo` in front of it when you do not log in as root.

| You want to | Command |
|---|---|
| see what runs and what is only on this server | `sudo yt2aorg-server --remove-everything --dry-run` (deletes nothing) |
| [send logs to the developers](#logs-for-the-developers) | `sudo yt2aorg-server --logs` |
| [go back](#go-back-to-the-version-before) after an update | `sudo yt2aorg-server --rollback` |
| remove the program and keep the data | the `Remove:` line at the end of the installation |
| [delete everything](#delete-everything) | `sudo yt2aorg-server --remove-everything` |

## Install from a folder

A **server bundle** is a folder with the program, its checksum and the script `get.sh`. It installs a server without a
published release and without a build on the server. On your own computer, in a checkout of the source:

```bash
make server-bundle SERVER_BUNDLE="$HOME/yt2aorg-bundle"
```

Copy the folder to the server and start the script in it. Write what you always use to log in to your server:

```bash
scp -r "$HOME/yt2aorg-bundle" root@203.0.113.10:yt2aorg-bundle
ssh -t root@203.0.113.10 sh yt2aorg-bundle/get.sh
```

As root, this script installs the service without the option `--service`. It still needs the internet for ffmpeg, yt-dlp
and Deno. The checksum finds a damaged copy. It does not prove who made the bundle.

The installation:

- creates the system user `yt2aorg`, which cannot log in, and its closed folder `/var/lib/yt2aorg`
- installs a systemd service with few rights, which starts with the computer
- writes a `config.yaml` with pauses of 3 to 6 minutes between two videos of a site, because YouTube often asks
  rented servers for a bot check when they are faster. An existing server keeps its settings
- asks for the archive.org keys and a Telegram bot. What you type is not shown and is in no command, no history and no
  log. Leave an answer empty to do it later: the server starts and waits for the keys
- tells `needrestart`, which every Ubuntu server has, not to restart the service during updates of the system. That
  would cut off an upload

## Move from an old server

This takes over the job list and the watched channels of a server that you started by hand:

```bash
sudo sh yt2aorg-bundle/get.sh --take-over /root/old-server/home
```

Name the folder that holds `jobs.sqlite`, or a backup of it: `jobs.sqlite` itself, or a `.tar` or `.tar.gz` file with it.
With the command from the internet, write `--service --take-over FOLDER` after `sh -s --`.

1. Stop the old server when no upload and no recording runs. The installer refuses while a program still uses the job list.
2. Switch it off for good, or it starts again with the computer: `sudo systemctl disable --now NAME`. The installer names
   services that it did not set up. It does not touch them.
3. Run the command above. The old folder is only read.

**Uploads that archive.org refused stay refused.** This is also true for those of an old version, which remembered them
only as failed. Nothing sends them again until you decide with `yt2aorg jobs retry`.

Not taken over: keys, logins of websites, settings, and videos on the disk. When the old server has recorded footage that is
not on archive.org, the installer says so. Do not delete the old folder before you have saved that footage.

A service that already has jobs or channels keeps them. It then takes only the uploads that were cut off, and the
refusals.

## Update

Run the command that you installed with again, with a newer bundle. Then the installer

1. **looks whether an upload or a recording runs.** If so, it shows what runs and asks: wait for the end, cut it off, or stop
   here. Without a terminal it stops and changes nothing, unless you add `--wait` or `--interrupt`. With `--wait` it
   goes on by itself.
2. **saves** the job list, the old program, the settings and the service definition in `/var/backups/yt2aorg`. The copy
   of the job list is checked. Without a good copy nothing is replaced. The last three backups stay.
3. replaces the program and restarts the service.

`yt2aorg archive` that you started yourself in another window is not seen. Wait for its end.

## Go back to the version before

```bash
sudo yt2aorg-server --rollback
```

It puts the program of the last backup back. If both versions read the same job list, the list stays as it is.

If they do not, the older one gets its old job list back, and **everything since the update is forgotten**: new jobs and
channels, and which uploads archive.org has refused since. The old version could send those again. The command says so and
goes on only after you type `FORGET` (without a terminal: `--forget-newer-jobs`). The state before the return is
saved too, so a second `--rollback` leads back to it.

## Logs for the developers

```bash
sudo yt2aorg-server --logs
```

This makes one file, `yt2aorg-support-….tar.gz`, in the current folder. It holds the log of the service of the last 14 days, the
messages of jobs with a problem, versions, the service definition, settings, counts of jobs, disk and memory.

Before anything is written,

- only the parts named above are packed. No file is copied from the folder of the server
- keys, tokens, passwords, cookies, logins, e-mail and IP addresses, chat IDs, links, titles, collections and names are
  removed
- the finished file is searched for the real keys, tokens, cookies and names of this server. If one is found, or if a
  key file cannot be read, there is **no file**, and the command says why

`README.txt` in the file says what was left out. A title that the server does not know, for example in the message of a
website, cannot be recognised. So look into the file before you send it.

## Delete everything

The normal removal keeps your data and says where it is. This one deletes it, too:

```bash
sudo yt2aorg-server --remove-everything
```

It first shows

- exactly what is deleted: the service, the program, the system user, `/var/lib/yt2aorg` with the queue, keys, logins
  and videos, the backups, and the file for `needrestart`
- what stays: everything that the installer did not create, such as other services, `ffmpeg`, a `work_dir` on another
  disk, links, and files of your own account
- **what is lost**: uploads that are not finished, footage that is not on archive.org, and recordings that run

Then it offers to make the file for the developers, and deletes only after you type `DELETE`. In a script, add
`--yes-delete-everything`. With `--dry-run` it shows the lists and ends.

It never follows a link out of its folders. When another disk is mounted inside the folder, it stops and deletes
nothing.

Old lines of the service stay in the log of the system until that throws them away.

## When it stops

| Message | What to do |
|---|---|
| `stopped, so that nothing is cut off` | An upload or a recording runs. Nothing was changed. Try again later, or add `--wait` |
| `the old server still uses …` | Stop the old server when no upload runs, then run the command again |
| `the backup of the job list failed` | Nothing was replaced. Free some disk space, then run the command again |
| `does not match its SHA-256 checksum` | Copy the bundle again |
| `no file was made, so nothing private can get out` | The line above says why. A key file that cannot be read must belong to the service: `sudo chown yt2aorg:yt2aorg FILE` |
| `programs of the user yt2aorg still run` | Nothing was deleted, but the service is off. End them, then run the command again |
| `another disk or folder is mounted at …` | Unmount it with `umount`, then run the command again |

None of these goes on by itself.

## Without the installer

The program does this work, and also for a server that you started by hand: `yt2aorg server status`, `support`, `take-over`,
`backup` and `restore`. `yt2aorg server --help` explains them. `status` ends with exit status 3 while a stop would cut off an
upload or a recording.
