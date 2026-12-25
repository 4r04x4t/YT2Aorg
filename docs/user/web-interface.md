# The web interface

[Magyarul](web-interface.hu.md)

`yt2aorg serve` has a web interface in English and Hungarian. In your browser you see whether the
server works, what it is doing and what it needs from you. You can add videos, follow the queue, watch
channels, and enter your archive.org keys.

## The first evening

There are two computers: the **server**, where YT2Aorg runs, and **your computer**, where your browser
is. If they are the same machine, skip step 2.

### 1. Install and start the server

Log in to the server as you always do. For a server that is to work day and night, install YT2Aorg **as a
service**. One command does everything on Linux and FreeBSD; it shows its plan and asks first:

```bash
curl -fsSL https://raw.githubusercontent.com/4r04x4t/YT2Aorg/main/deploy/get.sh | sudo sh -s -- --service
```

If you are logged in as root and the computer does not know `sudo`, leave that word out, here and below.

The service starts at once, and again after every restart of the computer. You can leave out the keys
when the installer asks for them, and enter them on the page later. Other ways to install it are in
[Getting started](getting-started.md) and [Running a server](../deploy/server.md).

**Only for a quick look** you can install the program for yourself and start it by hand:

```bash
yt2aorg serve
```

This server ends when you close the window. **It has its own folder**: its keys, queue and channels do not
move to a service that you install later, see
[From a server started by hand to a service](#from-a-server-started-by-hand-to-a-service).

The server also starts when the archive.org keys, yt-dlp, Deno or ffmpeg are missing: the queue waits, and
the web interface shows what to do.

### 2. Open a way from your computer to the server

The web interface answers only on the server itself, so that nobody else can reach it. An **SSH tunnel**
brings it to your computer. Open a new terminal window **on your computer** (Windows Terminal, macOS
Terminal or any Linux terminal) and run:

```bash
ssh -o ExitOnForwardFailure=yes -o ServerAliveInterval=30 -L 8091:127.0.0.1:8091 root@203.0.113.10
```

Instead of `root@203.0.113.10`, write what you always use to log in to your server. The server prints this
command too, often with the right address already in it.

It is an ordinary login. The part after `-L` means: "whatever opens port 8091 on my computer talks to
port 8091 of the server". **Leave this window open** as long as you use the web interface.

**PuTTY** (older Windows): in *Connection → SSH → Tunnels*, enter source port `8091` and destination
`127.0.0.1:8091`, press *Add*, then log in as usual.

### 3. Get a login link

In the window of step 2 you are on the server now. If YT2Aorg runs as a service, run there:

```bash
sudo yt2aorg web login
```

If you started the server by hand, leave out `sudo`:

```bash
yt2aorg web login
```

It prints a link that works **once**, within 10 minutes. Open it in the browser of your computer. You stay
logged in for 30 days, or until you have not used the page for 7 days.

If you use the Telegram bot, you can send it `/web` instead.

### 4. Finish the setup

The page shows what is missing, with the command that installs it. Run the commands on the server, in the
window of step 3. The page notices by itself when a part is ready.

The queue waits for the archive.org keys, yt-dlp, ffmpeg and a folder for downloads. On a new installation it also
waits for Deno, which YouTube needs. ffmpeg is not needed with `streams: separate`. As soon as everything is
there, the queue starts by itself. You can add links as soon as yt-dlp is installed; they wait in the queue.

## Where do I enter the archive.org keys?

In the web interface under **Settings → archive.org keys**, or from the button on the setup page.

1. Log in at <https://archive.org/account/login>.
2. Open <https://archive.org/account/s3.php>. It shows an *access key* and a *secret key*. If there are
   none, create them there.
3. Copy both into the form and press **Check and save**.

The server asks archive.org whether the keys work, stores them and uses them at once; no restart is needed.
Only the server's own user can read the file, normally `~/.config/internetarchive/ia.ini`, or
`/var/lib/yt2aorg/ia.ini` for a service. The web interface can replace the keys but never show them.

**In a terminal:** `yt2aorg setup` stores the keys of the user who runs it. It does **not** reach a
service, also not when you run it as root. When a service is installed, `yt2aorg setup` says so and prints
the longer command that does.

<a id="bot-check"></a>

## When the site asks for a bot check

YouTube often asks addresses of rented servers to prove that they are no robot. The page then says
"youtube.com asked for a bot check". The server leaves the site alone for one to several hours and goes on by
itself; **Try now** ends the wait early.

If this happens again and again, YouTube wants to see somebody who is logged in. Give the server **the login of a
browser**. It is stored encrypted, and used only when YouTube asks:

1. Think about which account you use. Whoever has the file can use the account, and YouTube may block an
   account that is used this way. An account made only for this is best.
2. On your computer, open a new private window, log in to YouTube there, and then open
   <https://www.youtube.com/robots.txt> in the same tab. Keep no other private tab open.
3. Save the cookies of `youtube.com` with a browser extension that writes the *Netscape* format
   (`cookies.txt`). Then close the private window and never use this login again, or the file stops working.
4. Copy the file to the server. Run this on your computer, in the folder of the file:

   ```bash
   scp cookies.txt root@203.0.113.10:
   ```

5. Log in to the server. For a service, run this there:

   ```bash
   sudo runuser -u yt2aorg -- env HOME=/var/lib/yt2aorg YT2AORG_HOME=/var/lib/yt2aorg \
     yt2aorg sessions add - --site youtube.com < cookies.txt
   ```

   If you started the server by hand, run `yt2aorg sessions add cookies.txt --site youtube.com`.
6. Delete the file on both computers: `rm cookies.txt`. Then press **Try now** on the page.

This login serves the jobs of whoever logged in with `yt2aorg web login`. If you came with the `/web` command of
the Telegram bot, your jobs use the logins of your Telegram user: send the file to the bot, or add `--user` and your
Telegram ID to the command. [Videos that need a login](login-sessions.md) has the details.

There is also the setting `cookies` in `config.yaml`, which uses one file for every request. If that file is not
where `config.yaml` says, the server starts all the same, and the setup page names the path. Instead of a login, a
proxy with another address can help. **Settings**, **Routes to the video sites** shows the ones that are set up, tests
them and switches them; [Routes](../config.md#routes) says how to set them up.

## Videos that are not for everybody

- **Age-restricted, or shown only after a login:** the job says **Waiting for a login**. Its page shows the complete
  command that saves one, and the job then starts by itself.
- **Members-only, premium or private:** the server skips them. An administrator can choose to keep them on the server,
  or to publish those of one channel after confirming that they own it or have the creator's permission. This is
  done on the command line, see
  [Members-only, premium and private videos](login-sessions.md#members-only-premium-and-private-videos). The web
  interface never publishes such a video without that confirmation.

## When something does not work

| What you see | What it means | What to do |
|---|---|---|
| `command not found` | YT2Aorg is not installed, or its folder is not in the `PATH` | If you have not installed it yet, do step 1. If you have, for yourself and not as a service: the program is `~/.local/bin/yt2aorg`. Run `export PATH="$HOME/.local/bin:$PATH"`, or log out and in again. After `go install` it is `~/go/bin/yt2aorg`; write this instead of `yt2aorg` |
| "This site cannot be reached" | The tunnel is closed, or you typed the address of the server | Run the command of step 2 again. The address in the browser is always `http://127.0.0.1:8091` |
| `ssh` says "Address already in use" | Another program uses port 8091 on your computer, perhaps an older tunnel | Close the older window. Or use another number in front, `-L 8092:127.0.0.1:8091`, and write the same number into the link: `http://127.0.0.1:8092/login#t=…` |
| `channel 3: open failed: connect failed: Connection refused` in the window of the tunnel | The tunnel works, but the server is not running | Start the server. The page then goes on by itself, and the messages stop |
| The page says "The server does not answer" | After your computer was asleep, the tunnel is usually gone | Run the same command again. You stay logged in, and the page goes on by itself |
| "This login link does not work" | Every link works once and only for a short time | Run `yt2aorg web login` again |
| "The server could not log you in" | Often the disk is full | Free up space; the log of the server names the reason |
| `web login` says that no server is running | The server has stopped, or it runs for another user | Start it, or use the command that the message shows |
| The server was restarted and the page is gone | `yt2aorg serve` ends when its window is closed | Install it as a service (step 1); then it starts by itself |
| "archive.org refused an upload: nothing is sent until you decide" | Its spam check holds everything back. Live streams are still recorded and wait on the disk | Follow [these steps](../deploy/server.md#archiveorg-takes-an-upload-for-spam). The page names the upload, what waits and the commands, and warns before the disk is full |
| "The disk of the server is full" | The queue waits, and videos that are downloaded already are still uploaded | Free up space, or [download to another disk](../deploy/server.md#downloads-on-another-disk) |
| "No video starts: archive.org's spam check refused an upload" | Every further upload could make it worse, so the queue waits for you | Send archive.org's answer to info@archive.org, then try that job again or cancel it |
| Any other reason why a job waits or has stopped | The page of the job names the cause, the next step and when it goes on | See [Why it stops, and when it goes on](why-it-stops.md) |
| Keys, queue and channels are gone | The service has its own folder | See [the next section](#from-a-server-started-by-hand-to-a-service) |

## From a server started by hand to a service

If the server that you started by hand is an older version, first read [Upgrading a server](../deploy/upgrade.md).

A service runs as a user of its own, with its own folder `/var/lib/yt2aorg`. On its first page you therefore
see an empty queue, no channels, missing keys, and you have to log in again. Nothing is lost: the old data is
still in the folder of your user, normally `~/.local/share/yt2aorg`.

- **Keys:** enter them again on the page.
- **Logins of websites:** save them again, because they can only be opened with the secret key in the old folder.
- **Queue and channels:** the installer [takes them over](../deploy/server-care.md#move-from-an-old-server) with
  `--take-over`, together with the uploads that archive.org refused. Or copy them by hand. Wait until no upload runs, then stop the server that you
  started by hand with Ctrl+C. **This replaces what the service has in its queue by now:**

  ```bash
  sudo systemctl stop yt2aorg
  sudo sh -c "rm -f /var/lib/yt2aorg/jobs.sqlite*; cp $HOME/.local/share/yt2aorg/jobs.sqlite* /var/lib/yt2aorg/; chown yt2aorg:yt2aorg /var/lib/yt2aorg/jobs.sqlite*"
  sudo systemctl start yt2aorg
  ```

  On FreeBSD write `service yt2aorg stop` and `service yt2aorg start` instead of the `systemctl` lines.

- **Settings:** copy what you changed from `~/.config/yt2aorg/config.yaml` to
  `/var/lib/yt2aorg/config.yaml`.

Do not start `yt2aorg serve` by hand while the service runs: that would be a second server with a queue of
its own, and without a page, because the address is taken.

## On a phone

A phone has no terminal for the tunnel. Either use an SSH app that can forward ports, or give the server an
address of its own with HTTPS:

1. Point a name, for example `archive.example.org`, to your server.
2. Run a reverse proxy with a certificate in front of YT2Aorg; [Running a server](../deploy/server.md) has
   examples for Caddy and nginx.
3. Write these two lines into `config.yaml` (**Settings → Settings of the server** shows the command that
   opens it) and restart the server:

   ```yaml
   web:
     public_url: https://archive.example.org
   ```

YT2Aorg refuses to listen for other computers without HTTPS, because a login could be read on the way.

## The pages

- **Overview**: whether the queue works, what needs your attention and the next step, what is running, what
  was archived last, free disk space and the data cap.
- **Add**: paste links, one per line and at most 50, or choose a text file. Nothing is downloaded before you
  have seen the preview and chosen a collection. Videos that archive.org has already are named there and skipped.
  Comments and the chat of streams can be chosen, too; the settings of the server are selected at first. One video
  needs no collection: it goes into archive.org's public one. Several videos and channels need the name of one:
  `opensource_movies` for videos that are meant to stay, `test_collection` for a try (archive.org removes most items
  in it after 30 days), or your own, which archive.org creates on request once you have at least 50 items there. The limits of the bot apply here too, for example
  `telegram.max_queued_jobs`; see [Configuration](../config.md).
- **Queue**: what runs and what comes next, everything that needs you, and the history. A job that has
  stopped or waits for a login says why and what to do. The page of a finished job says how many comments and chat
  messages its item holds, and what is missing and why; jobs of older versions did not note this.
- **Channels**: the server looks for new videos of these channels and archives them by itself. For a channel of
  Twitch, the page also says when Twitch deletes the oldest broadcast, and which ones are too large for the daily
  limit. See [Watched channels](channels.md).
- **Settings**: language, keys, installed tools, logged-in devices, and the settings of the server as they
  are in use. They are changed in [`config.yaml`](../config.md).

The page works with a keyboard and a screen reader, follows the light or dark setting of your system, and
loads nothing from other websites.

## Staying safe

- A login link is like a key: do not pass it on. If a link that you have not used "does not work", someone
  else may have used it. Log in with a new one and choose **Settings → Log out everywhere**.
- Archived videos are **public**. Add only what you may share.
- Use the tunnel only on computers whose users you trust. Browsers do not separate the ports of
  `127.0.0.1`: another program that you run there and open in the same browser could receive the login of
  this page. The same is true for another user of the server who takes port 8091 while YT2Aorg is stopped.
  Such a program can also leave something in your browser that keeps working after YT2Aorg is back and
  reads what you type, the archive.org keys too; a new login does not remove it. If other people can log in
  to the server or use your computer, use `public_url` with HTTPS, where neither is possible. If you
  suspect it has happened, delete the website data of `127.0.0.1` in your browser, or use another browser,
  and create new keys at archive.org.
- Whoever has administrator access to the server can always create a login link.

To switch the web interface off, write this into `config.yaml` and restart the server:

```yaml
web:
  enabled: false
```
