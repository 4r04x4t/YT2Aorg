# ADR-0020: Google Colab as a notebook for small lists

- Status: Proposed. It narrows plan decision D29, which is the owner's, see
  [For the owner to confirm](#for-the-owner-to-confirm)
- Date: 2026-12-23
- Plan decisions: D18, D29, D31, D33
- Replaces the sentence about Google Colab in [ADR-0006](0006-workers-and-hosting.md)

## Context

D29 wanted a notebook with three offers: archive links, run a temporary attached worker
(`worker --poll`), or run the bot for the session. The first notebook could not work, because it needed
a release and there is none.

Google's [FAQ](https://research.google.com/colaboratory/faq.html) (read on 2026-12-23) forbids on all
managed runtimes "file hosting, media serving, or other web service offerings not related to interactive
compute with Colab" and "connecting to remote proxies". Free of charge it also forbids "remote control
such as SSH shells", "bypassing the notebook UI to interact primarily via a web UI" and "running
distributed computing workers". The last three are lifted by a positive balance of compute units, and
come back in the middle of a session when it is used up. Sessions last at most 12 hours free of charge
and may end at any time.

An upload that is cut off leaves an item without a video. `yt2aorg archive` has no memory: its next run
can only be told with `--fill-incomplete` to complete such items, all of them and without any proof. Jobs
of the queue keep a journal of what they sent ([ADR-0014](0014-interrupted-upload-recovery.md)).

## Decision

### What the notebook does

- It archives links and nothing else. The attached worker and the bot are dropped from D29: the worker is
  forbidden free of charge, and a bot is remote control of a session that nobody watches. There is no web
  interface, tunnel or proxy setting. The notebook is the same for paid plans.
- The program comes from `deploy/get.sh`: the newest release with its checksum, or a build of a named
  branch or commit while there is none. The notebook shows the version and the commit. Since 2026-12-25 it can also
  come from a file, see [A program from a file](#a-program-from-a-file).
- Keys go from Colab Secrets or a hidden question into the environment of the program, and nowhere else.
  The object that holds them does not show them in Colab's list of variables.

### The queue instead of `archive`

- `yt2aorg jobs run [link]...` fills the queue, works on it in the foreground, one complete video after
  another, and ends. It starts no server, bot or web interface. It ends when nothing waits, when the next
  video may only run after more than 35 minutes (`--max-wait`), which is always so after a bot check, or
  when every further video would meet the same problem: rejected keys, or a collection that refuses the
  first item of the run. Live jobs are left alone.
- Who may see a video decides the same way as everywhere ([ADR-0018](0018-login-sessions-and-access.md)). A
  site that says nothing about it is no obstacle. A video that needs a login uses the saved login of the
  job's user, and waits as `needs_session` when there is none; the run says how many wait. Videos that are
  not for everybody are left out unless this computer has a choice or a confirmation for them.
- `--limit N`, also for `archive`, takes the next N videos that archive.org does not have. A video that it
  has costs no request to the video's site when the list names its ID. The videos of a long list are looked
  for together, no further than the limit needs.
- What a site deletes by itself, such as a past broadcast on Twitch, runs first, the oldest before the
  others. A stream that has not ended does not keep the run waiting: nobody knows how long that takes.
- `--replace-waiting` makes the links of the form the whole list. Jobs that began an upload always stay and
  come first. Without it a corrected collection would not reach videos that wait already, because a
  waiting job keeps its options.
- `--dry-run` shows the plan: number, length and size, videos that do not fit on the disk, items that exist
  already, and uploads that will be finished. Of more than three videos only the first one is looked at
  ([ADR-0022](0022-archive-first.md)): the lengths of the others come from their list, their size is
  estimated from the video that was looked at, and the plan says so. `--plan-details` looks at all. The
  plan is a part of `jobs run` and not of `archive`, because
  only the queue knows its own unfinished uploads and which site is left alone. `archive --dry-run` tells
  the sums and what does not fit as well.
- After a bot check a site is left alone, and that also holds for opening a channel and for a plan. The
  pause begins as well when the check comes there. It is stored in the queue, as before.
- A video that needs more space than there is stops at once. One video at a time has all the room, so a
  second attempt would find no more. A disk that is full altogether ends the run, but only after videos that
  are on it already have been uploaded, because that makes room.
- A broken link costs that link and not the list. Reasons have texts in the language of the user; the
  technical message is a field of the JSON line and goes to the log.
- `--json` prints one JSON object per line, for the notebook.

### Surviving the end of a session

- `jobs run --backup DIR` copies the queue to a directory, by default to none. The copy is written
  before each file of an upload is sent, because the journal is what proves later whose item it is, and
  after each attempt. `jobs restore DIR` lets another computer go on with it.
- The copy holds the work and nothing that opens a door: jobs, watched channels, pauses and the record of
  live recordings. Login sessions, proxies, and the choices and confirmations for videos that are not for
  everybody stay out of it, and so do the secret key and the private folder, which are not in the database.
  The list of tables and columns that are copied is in `sqlstore/snapshot.go`; what is not named there is not
  copied, and a test fails for a new column until somebody has decided. So another computer cannot publish
  a closed video because of a confirmation that was given here. The same list applies when a copy is read.
- A job that waits for a login (`needs_session`) goes with the queue and keeps waiting, without the name of
  the login that was tried. On the other computer it starts when somebody adds a login there. What the site
  has said about who may see the video goes along too, because that protects it.
- `jobs restore` brings the rows into the queue of the computer. Its own logins, choices and confirmations
  stay.
- One session at a time uses the copy. `session.json` names it, and it renews the time in there. Two
  sessions would take each other's item for their own unfinished one and replace its files, because both
  hold the same journal. `jobs restore` therefore waits until the other session was silent for two and a
  half leases (5 minutes), and refuses when it shows itself. A session that finds another name in the
  file stops before it sends its next file, as ADR-0014 demands when the journal cannot be stored.
  `jobs run --backup` does not replace a copy that it has not read.
- A computer that has jobs already keeps them and takes over only the uploads that were cut off, with
  their journals, and the pauses of sites. Everything else can be found out again from the links and from
  archive.org. So it does no harm to fetch the copy late.
- SQLite never works on the mounted Google Drive. The copy is written as a new database on the local disk,
  so it also holds no remains of deleted rows, and its bytes go to the Drive. Two copies are written in turn, each with a note that holds a number
  and a checksum. A copy that broke off is recognised and the other one counts.
- A copy that fails, for example on a full Drive, is tried again in the same place, so the good one stays.
- A Drive that does not answer costs 30 seconds and a message. During the work archiving goes on. At the
  start the run ends, because nobody knows then who uses the copy.
- Without the copy, a new job meets the unfinished item of the lost session and stops with
  `incomplete_item`. Nobody but the user knows whose it is, so `jobs retry --item-is-mine` now answers this
  case too. The notebook asks in a step of its own, for one item at a time.

### A program from a file

Added on 2026-12-25, because the notebook has to work before anything is published.

- `make colab` (`go run ./deploy/colab/notebook -build DIR`) makes a folder with a static program for linux/amd64, its
  checksum, the notebooks and a guide per language. It refuses a program that Colab cannot run, and a folder
  with other files.
- The notebooks of that folder differ from those in the repository in two first values only: `version = "my file"` and
  the checksum of the program. So they belong together, and the notebook still installs a release or a build.
- The file comes from the folder view, the file chooser or Google Drive. The bytes that are compared with the checksum are
  the bytes that are written and started. A checksum file beside the program is not read: whoever changes one can change both.
- Hosting the program somewhere for download was rejected: it would be a publication.
- With a file, `deploy/get.sh` is not needed. The program installs yt-dlp and Deno itself (`setup`). ffmpeg is a part
  of Colab's image.

### Uploads that archive.org refuses

Added on 2026-12-25.

- `jobs run` names the refused videos of a list, in the plan too, and its last JSON line has the upload that holds the queue
  (`held`). Before, such a video was left out without a word.
- The notebook sends a refused upload again only from step 6 and after a typed word. A choice in a form would not be enough: a form keeps its
  choice, and *Run all* would send again.
- The refusal is in the copy of the queue. A plan writes that copy as well, so that Google Drive can be connected after the refusal.
  Without a copy, a new session cannot know about it. The notebook says so.
- A copy of a newer format is reported as `copy_too_new` and stays. It used to count as damaged and was put aside, which would have
  lost the refusals. Older formats are migrated.
- The notebook refuses a program that does not remember refusals. It looks for words in `jobs run --help`, and a test keeps them there.

### What a session does not know

Added on 2026-12-25 after a review.

- An item keeps the collection in which its upload began. `jobs run --json` therefore names the collections of an upload that goes
  on, in the plan and in the result: those that archive.org lists, or else those of the job. The notebook compares them with the
  form and warns, because a trial in `test_collection` is deleted. It does not refuse: the upload would stay cut off then.
- Without a copy in Google Drive, a new session cannot see an upload that archive.org does not show yet. The program could only
  guess, so the texts ask people to wait a day. How long the real archive.org takes was not measured; a day is what the queue
  itself allows before it calls a file unlisted.
- When step 3 has failed, steps 4, 5 and 6 send nothing. Another session may be uploading the same video.
- Step 3 reads all notes before it changes one, and notes in a file on the local disk that they are still missing. The
  queue belongs to the session after the first try, so a second one could not tell otherwise.
- Step 1 notes the checksum of what it installed and compares it at every run. The steps after it do not compare again: whoever
  can change the file on this computer can change the notebook too.

### One source for all languages

`deploy/colab/notebook` generates a notebook per language from the cells and a text file per language. The
notebooks are checked in, because Colab opens files from GitHub. A test fails when they are out of date.

## For the owner to confirm

1. The notebook only archives links. The attached worker and the bot of D29 are dropped.
2. The plan looks at one video only and estimates the others, unless `look_at_every_video` is ticked.
3. A copied queue takes no choices along, not even `keep-private`. On the other computer such videos are left out until
   somebody chooses again there.

## Consequences

- D29 in PLAN.md, and the lines about Colab in the design of the serverless workers, have to drop the
  worker.
- When both copies in the Drive are older than the last file that arrived, the item is not proven and the
  user is asked, as without a copy.
- Without a copy, two sessions with the same links do not know of each other. The notebook tells people to
  look under *Runtime > Manage sessions* first. The same is true when a session has lost its Drive.
- A video that was archived in `test_collection` is not archived again until archive.org has deleted it
  there. The program never moves an item, so the notebook names the collection in every plan, counts such
  items, and tells people to try it out with a video that they need not keep.
- Whoever opens the notebook from GitHub gets its newest version, and a copy in Google Drive stays as it
  is. Both install the newest program, so options and JSON lines that the notebook uses must stay.
- A program from a file is not updated by itself. Whoever made the folder makes a new one.
- Colab itself is not part of the tests. Its secrets, Drive and file chooser are imitated, with the
  versions of Python, IPython and ipykernel that Google
  [publishes](https://github.com/googlecolab/backend-info).
