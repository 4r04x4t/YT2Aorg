# Google Colab

[![Open in Colab](https://colab.research.google.com/assets/colab-badge.svg)](https://colab.research.google.com/github/4r04x4t/YT2Aorg/blob/main/deploy/colab/YT2Aorg.ipynb)
English ·
[![Megnyitás a Colabban](https://colab.research.google.com/assets/colab-badge.svg)](https://colab.research.google.com/github/4r04x4t/YT2Aorg/blob/main/deploy/colab/YT2Aorg.hu.ipynb)
Magyar

Google Colab lends you a computer for a few hours. The notebook installs YT2Aorg there and archives
your links on archive.org. You only need a browser, a Google account and an archive.org account.

**It is for smaller lists, not for thousands of videos.** Google can end a session at any time, and
free of charge it lasts 12 hours at most. For large channels, for channels that should be watched and
for live streams, use [a computer of your own](README.md).

## How to use it

1. Open <https://archive.org/account/s3.php> while you are signed in. It shows an access key and a
   secret key.
2. Open the notebook with the button above. In the bar on the left, click the key symbol (*Secrets*).
   Add `IA_ACCESS_KEY_ID` with the access key and `IA_SECRET_ACCESS_KEY` with the secret key, and
   switch on *Notebook access* for both.
3. Run **step 1** (install) with its round play button. Google warns that the notebook was not written
   by Google; that is true, and you can read all of it here.
4. Run **step 2** (keys). It asks archive.org whether the keys are valid.
5. In **step 4**, paste your links and run it. `dry_run` is ticked, so you only see the plan: how many
   videos, how many hours and how many gigabytes, and what archive.org has already. To spare the site, only
   the first new video of a longer list is looked at. The lengths of the others come from the list, and their
   sizes are estimated.
   For the first trial take a video that you do not need to keep, see `collection` below.
6. If you like the plan, untick `dry_run` and run step 4 again. One video after another is
   downloaded, uploaded, checked and deleted. At the end you get the links of the new items.

| Field in step 4 | Meaning |
|---|---|
| `links` | Videos, playlists or channels, separated by spaces. Other words do no harm. Empty: go on with the last list and its settings |
| `links_from_file` | Choose a text file (.txt or .csv) with the links |
| `collection` | `test_collection` for trying it out: archive.org deletes its items after about 30 days, and until then the same video cannot be archived anywhere else. `opensource_movies` is for videos that are meant to stay. Or the name of a collection that archive.org gave you; you can [ask for one](https://help.archive.org/help/collections-a-basic-guide/) once you have at least 50 items on one subject |
| `allow_whole_channel` | For channels and playlists that go into `opensource_movies`. That is archive.org's public collection, which everybody shares, and you cannot move the videos out of it later. So the notebook asks first, and only uploads when you tick this |
| `comments`, `chat` | What is kept beside the video, see [Comments and chat replays](../user/comments-and-chat.md) |
| `limit` | How many new videos to take now. Videos that archive.org has already do not count, so running the step again goes on with the next ones |
| `look_at_every_video` | The plan looks at every video. It is more exact and names those that cannot be archived, but the site gets twice as many requests and is more likely to ask whether you are a robot |
| `dry_run` | Only show the plan |

The quality needs no setting: the best one that the site offers is kept unchanged.

## When the session ends

That is normal and nothing is lost.

1. Look under *Runtime > Manage sessions* whether the old session still runs. It may do so after you
   have closed the page. Then let it finish, or end it there. **Two sessions must not work on the same
   list:** they would upload the same videos twice.
2. Open the notebook again and run steps 1 and 2, and step 3 if you used it before.
3. Run step 4 again: with an empty links field after step 3, otherwise with the same links and settings.

| What | Without step 3 | With step 3 (Google Drive) |
|---|---|---|
| Videos that are on archive.org | left out | left out |
| Your links and settings | in the form, if you saved the notebook | in the Drive; leave `links` empty |
| The upload that was cut off | Step 4 shows its page on archive.org. If you began it, paste the address into step 5 | finished by itself |
| Pause after a bot check | forgotten | kept |
| Another session that still works | nobody can tell: look for it yourself | step 3 waits up to 5 minutes to find out, and refuses |

If you remember step 3 only after step 4, run it then, and step 4 once more. The new list stays, the
upload that was cut off is taken over from the Drive, and the links of the lost session are kept there in
`links-before.txt`.

An upload that was cut off leaves an item without its video on archive.org. The program never touches
an item unless it can prove that it made it. That proof is a note of what was sent, and step 3 keeps a
copy of it in the folder `YT2Aorg` of your Google Drive. The copy is renewed before every file and after
every video. If Google Drive had not received the last change yet, or was full, the copy before it
counts; if that is not enough as a proof, step 5 helps. When both copies are damaged, step 3 moves them
to a folder of their own and begins a new list.

The stop button of a step is safe too. The next run goes on.

## What is stored where

- **Keys:** in the *Secrets* of Colab, or typed into a hidden field for one session. They are handed
  over only to the program. They are never in a cell, in the output, in the notebook, in the log or in
  Google Drive.
- **Google Drive** (only with step 3): the list with the state of each video, your links and settings, a
  list of results (`report.txt`), and the logs of the last sessions. No keys, no logins and no videos. Google's
  permission covers your whole Drive while the session lasts; the notebook uses only the folder
  `YT2Aorg`. One session at a time can work with it.
- **The notebook:** sharing it shares its text, what you typed into the forms (so also your links) and
  saved outputs. The notebook has the setting *Omit code cell output when saving this notebook*, so
  outputs are not saved. Secrets, the files of the session and your Drive are not shared.

## Google's rules

From the [Colab FAQ](https://research.google.com/colaboratory/faq.html), read in December 2026:

- On every Colab computer Google forbids, among others, "file hosting, media serving, or other web
  service offerings not related to interactive compute with Colab", "connecting to remote proxies" and
  "using multiple accounts to work around access or resource usage restrictions".
- Free of charge it also forbids remote control such as SSH, "bypassing the notebook UI to interact
  primarily via a web UI" and "running distributed computing workers". Such sessions may be ended
  without warning.

So the notebook has no web page, no tunnel, no Telegram bot, no proxy setting and no worker for a server
elsewhere. A paid plan with a positive balance of compute units lifts the second list, not the first.
Resources are not guaranteed there either, and a session that has used up its units falls back to the
free rules. That is why the notebook is the same for everybody.

The program refuses `proxy`, `--proxy` and [routes](../config.md#routes) on Colab, also outside of the notebook, and says so.
It recognises Colab by `YT2AORG_PLATFORM=colab`, which the notebook sets, and by `COLAB_RELEASE_TAG`, which Google's own
open source code there reads.

## Problems

**The site wants to know whether you are a robot.** YouTube often asks that on the computers of
Google and other hosts. The program stops asking the site and says how long to wait. During that time no
step asks it again, not even for a plan or for the videos of a channel. A new session only knows of the
pause with step 3. Wait that long. Such videos are better archived from your own server or a computer at
home. Do not look for ways around it.

**archive.org's spam check refused an upload.** No other video starts, because every further upload could make
that worse. Send the answer that step 4 shows to info@archive.org. Running step 4 again does not help. For the
other videos begin with a new computer (*Runtime > Disconnect and delete runtime*), without step 3 and without the
link of that video.

**archive.org is too busy.** The line below step 4 says so and names the time of the next try. The upload waits
and goes on by itself while the session lasts.

**archive.org accepted a file and does not list it.** Open the item a day later. If the file is still missing, ask
info@archive.org.

**The keys are not accepted any more.** Create new ones, correct them under *Secrets*, then run step 2 and step 4.

**The copy of the list cannot be written.** Archiving goes on, and the copy is tried again after the next step of a
video. Look whether your Google Drive is full.

**The session ended.** Google does not say so before. After steps 1 to 4 the notebook tells when the last session was
cut off, if step 3 was used.

[Why it stops, and when it goes on](../user/why-it-stops.md) lists every reason. `report.txt` holds the reason, what
you can do and when it goes on for every video that was not archived, and why each run ended.

**A video is "already on archive.org", but I want to keep it.** If it is only in `test_collection`,
archive.org deletes it there after about 30 days. Then archive it again with another collection. Only the
staff of archive.org can change the collection of an item.

**A video needs a login.** The notebook does not sign in to video sites, so it leaves out videos for adults
and for members. YT2Aorg on [a computer of your own](README.md) can use
[your login](../user/login-sessions.md).

**The disk is full, or a video does not fit.** The computer has to hold one complete video, and for a
short time twice. The plan names videos that are too large, as far as it has looked at them. A new computer with an empty disk comes with
*Runtime > Disconnect and delete runtime*, then step 1.

**`opensource_movies` or another collection is refused.** Your account may not add items there. Use
`test_collection` to find out whether everything else works.

**The installation fails.** Run step 1 again. While YT2Aorg has no release, step 1 builds the program from
its source code, which needs GitHub and go.dev. The field `version` can name a release (`v0.2.0`), a
branch or a commit; step 1 shows which commit was installed.

**Anything else.** The folder view on the left has `yt2aorg/log.txt`. It holds no keys, but it does name
your videos.

## For maintainers

`YT2Aorg.ipynb` and `YT2Aorg.hu.ipynb` are generated. Edit `deploy/colab/notebook/cells` (the steps) and
`deploy/colab/notebook/text` (one file per language), then run:

```bash
go run ./deploy/colab/notebook
```

A test fails when the notebooks are out of date or when a language lacks a text. For a new language, copy
`text/en.json` to `text/<language>.json` and translate it. The program has to know the language too,
because it writes the lines about each video.

The [journeys](../../test/journeys/README.md) run the notebooks in a real Jupyter kernel with an imitated
`google.colab`, against copies of archive.org, YouTube and GitHub. The reasons for this design are in
[ADR-0020](../adr/0020-google-colab.md).
