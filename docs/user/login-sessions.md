# Videos that need a login

Some videos are not shown to everybody: age-restricted ones, those that ask for a login, and those for
members. YT2Aorg can archive them with a login that **you** provide. Without one it still archives everything
that is open, and tells you what is waiting.

| Video | What happens |
|---|---|
| public, unlisted, or shown to visitors without a login | archived, with or without a login |
| age-restricted, or shown to everybody who has an account | archived when a fitting login exists; otherwise the job waits as `needs_session` and starts by itself once you add one |
| members-only, premium or private, or shown only to certain accounts | **skipped**, until an administrator chooses otherwise, see [below](#members-only-premium-and-private-videos) |

## Before you start

- **Use a separate account, not your main one.** The documentation of yt-dlp warns that YouTube can ban an
  account that is used this way, for a while or for good. A main account can also hold your mail and photos.
- The exported file is as good as a password: whoever has it can use the account. Never send it to anybody,
  never paste its text into a chat, an issue or an e-mail.
- Only use an account that is yours.

## 1. Export the login

1. Install a browser extension that saves cookies as `cookies.txt` in the **Netscape** format and works without
   sending them anywhere. The FAQ of yt-dlp names suitable ones. Check the name exactly: there have been
   harmful copies.
2. Allow the extension in private windows (in the browser's extension settings).
3. Open a **new private window** and log in to the website with the separate account.
4. For an age-restricted video, open one now and check that it plays. If the website asks to confirm the age
   of the account, do that first.
5. In the same tab, open `https://www.youtube.com/robots.txt`. This page does nothing, so the website has no
   reason to renew the login while you export it.
6. Export the cookies **of this website only**, as `cookies.txt`.
7. **Close the private window without logging out.** Logging out would end the login that you just saved, and
   a window that stays open can replace it.

## 2. Give it to YT2Aorg

**On the command line.** This is the safest way, as the file does not leave your computer:

```bash
yt2aorg sessions add cookies.txt --site youtube.com --age-verified
```

If YT2Aorg runs as a service on Linux, the login has to be saved for the service's account. Send the file
through standard input, as that account cannot read your files:

```bash
sudo runuser -u yt2aorg -- env HOME=/var/lib/yt2aorg YT2AORG_HOME=/var/lib/yt2aorg \
  yt2aorg sessions add - --site youtube.com --age-verified < cookies.txt
```

**In the Telegram bot.** Send the file to the bot in your private chat, with this caption:

```
/sessions add youtube.com age
```

The bot deletes your message afterwards. If Telegram does not allow it, the bot says so and you have to
delete the message yourself. The file passes through Telegram's servers; if you do not want that, use the
command line. A login that the bot recognises without this caption is not saved, and that message is deleted, too.
Files that the bot cannot read, such as archives or files over 1 MiB, may hold a login without the bot knowing: if
it asks you to, delete the message yourself.

**Then delete `cookies.txt`** from your computer and empty the trash.

Say truthfully what the account may do. YT2Aorg only uses a login for videos that match:

| Command line | Bot | Meaning |
|---|---|---|
| `--age-verified` | `age` | the account may watch age-restricted videos |
| `--member` | `member` | the account has access to members-only, premium or private videos |
| `--channel UC…` | `UC…` | use this login only for this channel; can be repeated. On Twitch it is the name in the channel's address |
| `--name second` | `name=second` | a name, to keep several logins for one website |
| `--user 123456` | | the login belongs to this Telegram user; only on the command line |

A login belongs to one person. Jobs of the bot's user 123456 use only the logins of that user, and nobody
else can see, use or remove them in the bot, not even an administrator. Logins that are added on the command
line without `--user` serve the command line and its jobs.

## 3. Look after it

```bash
yt2aorg sessions list
yt2aorg sessions check main --url "https://www.youtube.com/watch?v=…"
yt2aorg sessions remove main
```

When YT2Aorg runs as a service, run these commands, and the ones further below, as the service, see
[Commands for the service](../deploy/install-script.md#commands-for-the-service). Otherwise they look at your own data.

In the bot: `/sessions`, `/sessions check main`, `/sessions remove main`.

`check` with `--url` asks the website whether it shows this video with the login. Without `--url`, and in the
bot, it only looks at the saved copy.

| State | What to do |
|---|---|
| no known problem | nothing |
| ends soon, ended, logged out by the website | export the login again and add it with the same name; it replaces the old one |
| rests until … after a bot check | nothing; YT2Aorg leaves the account alone for a while, longer each time, and the jobs that need it start afterwards |
| not accepted by the website | check in the browser whether the account may watch the video; then export again. YT2Aorg tries it again after an hour, then after longer times, in case only one video was special |

To end a login everywhere, remove it here **and** log out of that device in the account's security settings.

### How YT2Aorg uses it

- A video is first requested **without** the login. The login is used only if the website refuses the video for
  a reason that a login can solve.
- If the website asks for a bot check, YT2Aorg tries **once** more with a fitting login. If that helps, the login is
  used for **all** videos of this website for the next hour, also for public ones, because requests without it
  would be refused again. If it does not help, the website gets a pause, as usual. YT2Aorg never solves such checks.
- Many websites, for example Twitch, do not say whether a video is for everybody. If YT2Aorg has reached such a video
  with a login, it asks once more without one. What a visitor without a login can see is public. What the website
  refuses them is treated as below, unless it says that any account is enough. If visitors get something else, such as a
  trailer, the video counts as members-only. If there is no clear answer, the video is not published.
- If you have a login marked `--member` for such a website and chose to keep or publish members' videos, YT2Aorg also
  looks once with this login at videos that visitors can see. Otherwise it would archive a trailer in the place of the
  film.
- If you save a login with a name that exists already, it keeps what you had said about the old one, such as
  `--age-verified`. To drop that, remove the login first.
- The login is stored encrypted. While yt-dlp runs, it gets a copy that only the service's account can read; the
  copy is deleted afterwards. If the server is killed or loses power in that moment, the copy stays on the disk until
  YT2Aorg starts again, one of its commands for logins runs, or you remove the login. If the website renews the
  login meanwhile, the new one is saved.
- A few videos can only be downloaded by ffmpeg, which would show the login to everybody who has an account on the
  server. YT2Aorg stops such a download as soon as yt-dlp announces it. The login can be visible for a moment.
- Cookies of other websites in the file are not saved. Logins never appear in logs, messages or in the item.

A `cookies:` file in `config.yaml` or `--cookies` still works for a single user. It is sent with almost **every**
request and is not encrypted, so a saved login is the better choice. The rules for closed videos are the same: on a
website that does not say who may see a video, YT2Aorg asks once more without the cookies, which costs one request
for each video.

## Members-only, premium and private videos

This also means recordings for subscribers on Twitch, posts for followers, bought videos, and every video that the
website refuses to visitors without saying that a free account is enough. These are **skipped** unless an
administrator chooses something else on the server. The choice can be made for one channel, or with `all` for every
channel without a choice of its own:

```bash
yt2aorg channels set UCxxxxxxxxxxxxxxxxxxxxxx --members-only keep-private
yt2aorg channels set twitch.tv/name --members-only keep-private
yt2aorg channels set all --members-only skip
yt2aorg channels choices
```

A channel is named by its ID on YouTube and by the name in its address on Twitch. On other websites use the
`channel_id` that yt-dlp reports. If it reports none there, only `all` works.

| Choice | Meaning |
|---|---|
| `skip` | nothing is downloaded (default) |
| `keep-private` | the complete item is saved in a private folder on the server and **not uploaded** |
| `publish` | uploaded to archive.org, only after a confirmation and only for one named channel |

`keep-private` and `publish` also need a login with `--member`.

**`publish` puts the video on archive.org for everyone, and practically for good.** Choose it only for your own
videos or with the creator's permission. The program shows this sentence and asks you to type the channel ID:

> I own this content or have the creator's permission to publish it on archive.org.

Your name, the time, the channel and the exact text are recorded; `yt2aorg channels choices` shows them with an ID.
Setting the channel to `skip` or `keep-private` withdraws the confirmation, and also counts more than an earlier
confirmation of one of its videos. `all` does not touch confirmed videos; withdraw those one by one:

```bash
yt2aorg channels choices withdraw <ID>
```

Videos that are already on archive.org stay there. `all`, a playlist or an `@handle` cannot be set to `publish`.
A name on Twitch can be given to somebody else after its owner has changed it, so check from time to time that a
confirmed channel is still the right one.

If anything is unclear, such as a missing confirmation or an answer of the website that YT2Aorg does not know, the
video is **not** published.

A video that was public when it was archived stays on archive.org, also if the creator makes it members-only
later. Of a stream that was public at first, everything up to the last check that still found it open is published.
YT2Aorg checks that with every segment of 45 minutes, see [Watched channels](channels.md#live-recording).

### The private folder

```bash
yt2aorg private list
yt2aorg private publish <identifier>
yt2aorg private remove <identifier>
```

Kept videos lie in `private` in YT2Aorg's data directory, for example `~/.local/share/yt2aorg/private` or
`/var/lib/yt2aorg/private`. They have the same files and metadata as an item on archive.org. `publish` asks for the
confirmation if there is none for the channel, uploads the item, checks it and only then deletes the copy. If a file
has changed since it was saved, for example because the disk is damaged, nothing is uploaded and nothing deleted.

Kept videos stay until you publish or remove them, so watch the free space.

## Backup

The logins can only be opened with the file `secret.key` in YT2Aorg's configuration directory
(`~/.config/yt2aorg/secret.key`, or `/var/lib/yt2aorg/secret.key` for the service). It is created with the first login.

- Keep a copy of it, but **not together with** a copy of the database: both together open the logins.
- The copy that `yt2aorg jobs run --backup <directory>` makes is another thing. It holds the jobs only, without
  logins, choices and confirmations, so it is no backup of what this page describes.
- If it is lost, nothing else is lost. Jobs that need a login wait and say why. Remove the logins and add them again.
- Instead of the file you can set `YT2AORG_SECRET_KEY`.

When a new version changes the database, YT2Aorg first saves a copy next to it, for example `jobs.sqlite.v4.bak`, and
checks it. Without a good copy it does not start.
An older version cannot open the new database. How to go back is in
[Upgrading a server](../deploy/upgrade.md#going-back); logins that were added since are then missing.
