# Upgrading a server

[Magyarul](upgrade.hu.md)

This page is for a server that runs an **older version** of YT2Aorg and that you started yourself: by hand with
`yt2aorg serve`, or with `systemd-run` as a temporary unit. For an installed service see
[below](#when-it-is-an-installed-service).

Two rules matter more than everything else:

1. **No upload may be running when you stop the old server.** The older version keeps no record of what it has sent.
   An upload that is cut off leaves an incomplete item, and you have to tell the new version by hand that it is yours.
2. **Never use the old and the new program on the same data at the same time.** The new program changes the job
   database at its first start, also when that is only `yt2aorg jobs list`. The old one cannot open it afterwards.

## How long does the queue rest?

| | |
|---|---|
| Getting the new program ([step 2](#2-get-the-new-program)) | 5 to 15 minutes. The old server goes on meanwhile |
| Waiting for the right moment ([step 3](#3-wait-until-no-upload-runs-then-stop-the-server)) | until the current video is uploaded. The old server goes on meanwhile |
| **From the stop to the new start** (steps 3 to 6) | **a few minutes** |
| Changing the database | less than a second, also with 5,000 jobs |

Afterwards the queue goes on by itself, in the same order. A pause after a bot check stays. A download that was cut off
begins anew. Nothing is archived twice.

## What changes

- **The job database gets a new format** (version 4 becomes 15). All jobs and channels stay. Before the change YT2Aorg
  saves and checks a copy, `jobs.sqlite.v4.bak`, in the same folder. Without a good copy it does not start.
- **The server has a [web interface](../user/web-interface.md)** on `127.0.0.1:8091`, which only the server itself can
  reach. When another program uses that port, the server runs without it and says so. To switch it off, write
  `web.enabled: false` into `config.yaml`.
- **More videos are archived.** Unlisted ones and those of sites that do not say who may watch them are no longer
  refused. For age-restricted ones you can [save a login](../user/login-sessions.md).
- **`include_members_only` decides nothing any more**, neither in `config.yaml` nor as an option of `archive`. Videos for
  members are skipped until an administrator
  [chooses otherwise](../user/login-sessions.md#members-only-premium-and-private-videos) for a channel. Publishing them
  needs a confirmation.
- **`yt2aorg channels add` no longer changes a channel that is already watched.** Use `yt2aorg channels set` in your
  scripts.
- **An upload that archive.org refused as spam stops all uploads** until you decide about it, also one that is stored
  from before. Live streams are still recorded and wait on the disk. `yt2aorg jobs list` names the upload; see [what to
  do](server.md#archiveorg-takes-an-upload-for-spam).
- **Uploads that the older version gave up after "503 SlowDown" become blocked** with the reason `archive_refused`. Nothing
  sends them again but your `yt2aorg jobs retry`. The older version did not always keep the whole answer, so one of them
  may have been a spam verdict. The new one cannot know that, and goes on with your other videos. If archive.org has
  told you that it takes your uploads for spam, wait for its answer before you add videos.
- Comments and the chat of streams stay off until you [turn them on](../user/comments-and-chat.md).

Your `config.yaml` works as it is. The [changelog](../../CHANGELOG.md) has the whole list.

## 1. Find out how the server runs

Log in to the server as the user that started it. The first lines that `yt2aorg serve` printed name its folder: `Data: …`.

**Temporary unit:** look for its name, and save its definition, because it disappears when you stop it:

```bash
umask 077
systemctl list-units --all 'yt2aorg*'
systemctl cat NAME.service | tee "$HOME/yt2aorg-unit.txt"
```

Here and below, write the name from the list instead of `NAME`. The line `ExecStart=` shows the program, the lines
`Environment=` its settings. If the list is empty, the server may be a unit of your own user: then add `--user` to
`systemctl`, `systemd-run` and `journalctl` everywhere on this page, and leave out `sudo` in front of them.

If the server runs with `YT2AORG_HOME`, set the same folder in your window. Every command on this page needs it, or it
works on an empty queue somewhere else:

```bash
export YT2AORG_HOME=/root/yt2aorg-home
```

Without `YT2AORG_HOME` the data is in `~/.local/share/yt2aorg` and the settings are in `~/.config/yt2aorg`.

This must show the jobs that you know:

```bash
yt2aorg jobs list
```

If the shell does not find `yt2aorg`, or another one than the server runs (`command -v yt2aorg` shows which), write the
whole path of the right one, here and below.

## 2. Get the new program

This puts it into a folder of its own and touches nothing else. While there is no release, it is built from source, which
needs 1.5 GB of free disk space and 900 MB of free memory:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sh -s -- --no-setup --bin-dir "$HOME/yt2aorg-new"
```

At the end it names commands to try. **Do not run them yet.** With the new program, only these two are safe while the
old server runs:

```bash
"$HOME/yt2aorg-new/yt2aorg" version
"$HOME/yt2aorg-new/yt2aorg" check
```

## 3. Wait until no upload runs, then stop the server

Also wait for the end of a live stream that is being recorded, and of every `yt2aorg archive` in another window.

**Temporary unit.** This waits for the moment between two uploads and then stops the server. It can take as long as the
upload of one video. If it prints an error again and again, press Ctrl+C and go back to step 1:

```bash
until yt2aorg jobs list --lang en --state uploading,verifying | grep -q 'No jobs'; do sleep 2; done; sudo systemctl stop NAME.service
```

**Started by hand.** Find the number of the server in a second window. It is the first number of the line that ends with
`serve`:

```bash
pgrep -af 'yt2aorg.* serve'
```

Write it in the place of `NUMBER`. This waits for the same moment and then stops the server as Ctrl+C does. Do not press
Ctrl+C in the other window yourself: until you get there, the next upload can have begun.

```bash
until yt2aorg jobs list --lang en --state uploading,verifying | grep -q 'No jobs'; do sleep 2; done; kill -INT NUMBER
```

**Then look whether an upload was cut off all the same.** A job that was stopped goes back into the queue, so the state
alone does not show it. This lists every waiting job that had already chosen its item, with the address of the item:

```bash
for id in $(yt2aorg jobs list --lang en --state queued --limit 200 | grep -oE '^[0-9a-f]{32}'); do
  yt2aorg jobs show --lang en "$id" | sed -n "s|^Identifier: \(..*\)|$id  https://archive.org/details/\1|p"
done
```

No line means that nothing was cut off. Otherwise note the lines and open each address:

- *The page does not exist, or it shows a complete video.* You do not have to do anything.
- *The item is there without its video.* The upload was cut off. After the upgrade this job is blocked, because the old
  version kept no record that the item is yours. Let it complete the item: `yt2aorg jobs retry --item-is-mine <job ID>`

## 4. Make a backup

The backup holds your settings and jobs, and perhaps tokens and logins, so keep it to yourself. With `YT2AORG_HOME`:

```bash
umask 077
tar -C "$YT2AORG_HOME" --exclude=./work -czf "$HOME/yt2aorg-backup.tar.gz" .
```

Without it:

```bash
umask 077
tar -C "$HOME" -czf "$HOME/yt2aorg-backup.tar.gz" .local/share/yt2aorg .config/yt2aorg
```

Your archive.org keys are usually in a folder of their own. This saves them, too; if it says that the file does not exist,
the keys are in the environment of the server and there is nothing to save:

```bash
tar -C "$HOME" -czf "$HOME/yt2aorg-keys-backup.tar.gz" .config/internetarchive/ia.ini
```

The folder `work` is left out, because it only holds videos in progress. Do not delete it: it may hold a recording that is
not uploaded yet.

## 5. Replace the program

This keeps the old program beside the new one, as `yt2aorg.old`, and updates yt-dlp and Deno:

```bash
OLD=$(command -v yt2aorg)
mv "$OLD" "$OLD.old"
cp -p "$HOME/yt2aorg-new/yt2aorg" "$OLD"
yt2aorg version
yt2aorg setup --skip-keys
```

`OLD` has to be the program that the server runs. If the first line finds nothing or another one, write its path after
`OLD=`. If you may not write there, put `sudo` in front of `mv` and `cp`.

## 6. Start the server again

**By hand:**

```bash
yt2aorg serve
```

**As a temporary unit**, with every `Environment=` line of `yt2aorg-unit.txt` as a `--setenv` of its own:

```bash
sudo systemd-run --collect --unit=NAME --setenv=HOME="$HOME" --setenv=YT2AORG_HOME="$YT2AORG_HOME" "$(command -v yt2aorg)" serve
journalctl -u NAME.service -n 40
```

Then look whether everything is there:

- The server prints `OK` for each part that it needs, and then `server ready`. If it says `server waits for its setup`
  instead, the lines with `FAIL` name what is missing and the command that helps.
- `yt2aorg jobs list` begins with the numbers of jobs, and they are the ones you had.
- `yt2aorg channels list` names your channels.
- The folder of the data holds `jobs.sqlite.v4.bak`.
- `yt2aorg web login` prints the link to the web interface.

A temporary unit is gone after a restart of the computer. For a server that is to work day and night,
[make it a service](#from-here-to-a-service) once the upgrade has worked.

## 7. What to do afterwards

- **Blocked jobs do not start by themselves.** Look at them with `yt2aorg jobs list --state blocked`; the reason of one is
  in `yt2aorg jobs show <job ID>`:

  | Error kind | What to do |
  |---|---|
  | `access_unverified` | `yt2aorg jobs retry <job ID>`. The new version knows more kinds of videos that are open to everybody |
  | `age_restricted` | [Save a login](../user/login-sessions.md), then `yt2aorg jobs retry <job ID>` |
  | `archive_refused` | archive.org refused this upload before the upgrade. Ask info@archive.org about it first; then `yt2aorg jobs retry <job ID>` sends it once more |
  | `item_ownership_unverified` | An upload that was cut off, or an item of somebody else. Open the item. If it is yours: `yt2aorg jobs retry --item-is-mine <job ID>`. If not: `yt2aorg jobs cancel <job ID>` |

- **Watched Twitch channels** of an earlier version are in the list as `site-…`. Remove them and
  [add them again](../user/twitch.md#watch-a-channel), so that they are treated as Twitch channels.
- **Old video folders.** If the log says `files of an earlier run stay in the work directory`, delete the folders that it
  names, when no other yt2aorg runs.
- When everything works, you can delete `yt2aorg-new`. Keep the backup and `jobs.sqlite.v4.bak` for some weeks.

## Going back

You can return to the old version. The old job list is then the one from the moment of the upgrade: jobs, channels and
logins that were added since are missing. Videos that were archived since are found on archive.org and skipped.

1. Wait until no upload runs, and stop the server as in [step 3](#3-wait-until-no-upload-runs-then-stop-the-server).
2. Put the old program and the old job list back. Without `YT2AORG_HOME`, write `$HOME/.local/share/yt2aorg` in the first
   line instead:

   ```bash
   cd "$YT2AORG_HOME"
   rm -f jobs.sqlite jobs.sqlite-wal jobs.sqlite-shm
   mv jobs.sqlite.v4.bak jobs.sqlite
   OLD=$(command -v yt2aorg)
   mv "$OLD.old" "$OLD"
   ```

   The next upgrade makes a new copy. If there is still a `jobs.sqlite.v4.bak` with other jobs then, it stays, with the time
   at which it was made in its name.
3. If you have changed `config.yaml` since, take the old one from the backup. The old version refuses a file with keys
   that it does not know, such as `web`, `twitch` or `threads.live`.
4. Start the server as before.

**The old program does not remember what archive.org has refused.** The jobs in question are `failed` again. Do not retry
them and do not send their links again there, or it uploads them once more.

If the old program says `job database version 15 is newer than this binary supports`, the second step is missing.

## When it is an installed service

The installer does all of this, except for finding the right moment. Wait until no upload runs; the
[install script page](install-script.md#commands-for-the-service) shows how to run `jobs list` as the service. Then stop
the service, save its folder, and run the installer again:

```bash
sudo systemctl stop yt2aorg
sudo tar -C /var/lib/yt2aorg --exclude=./work -czf /root/yt2aorg-backup.tar.gz .
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sudo sh -s -- --service
```

The queue rests while the program is built, 5 to 15 minutes. The installer starts the service at the end.

## From here to a service

A service has an account and a folder of its own, so it begins with an empty queue. How to install it and take your keys,
settings, jobs and channels along is described in the
[guide of the web interface](../user/web-interface.md#from-a-server-started-by-hand-to-a-service). Its commands copy from
`$HOME/.local/share/yt2aorg`; if your server used `YT2AORG_HOME`, write that folder instead. Do it when no upload and no
recording runs, and do not start the old server again afterwards.
