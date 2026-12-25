# YT2Aorg on Google Colab

[Magyarul](README.hu.md)

This folder has everything to archive smaller lists of videos on archive.org with a computer that
Google lends you. It needs no published version of YT2Aorg.

| File | What it is |
|---|---|
| `YT2Aorg.ipynb`, `YT2Aorg.hu.ipynb` | The notebook in English and Hungarian. One of them is enough |
| `yt2aorg-linux-amd64` | The program |
| `yt2aorg-linux-amd64.sha256` | Its checksum. The notebooks in this folder know it already |

## The first time

1. Open <https://colab.research.google.com>, choose *File > Upload notebook* and take `YT2Aorg.ipynb`.
2. Open <https://archive.org/account/s3.php>. In Colab, click the key symbol (*Secrets*) on the left. Add
   `IA_ACCESS_KEY_ID` and `IA_SECRET_ACCESS_KEY` with your two keys, and switch on *Notebook access* for both.
   Never type a key into a cell or a form.
3. Click the folder symbol on the left and drag `yt2aorg-linux-amd64` into the list of files. Wait until the
   circle of the upload at the bottom is gone.
4. Run step 1. It compares the program with its checksum and installs what it needs. If you left out
   point 3, it asks for the file.
5. Go on with the steps as the notebook says. Step 4 begins with a trial run, which uploads nothing.

A new session needs the program again. To avoid that upload, put `yt2aorg-linux-amd64` into your Google Drive, into a
folder with the name `YT2Aorg`, and choose `my file in Google Drive` in step 1.

## Good to know

- Use the program and the notebook from the same folder. Step 1 does not start a file with another checksum.
- Keep the list in your Google Drive (step 3). A session may end at any time, and the next one then finishes the
  upload that was cut off. It also knows then what archive.org has refused.
- Without step 3, wait a day after a session that ended early before you use the same links again. archive.org may not
  show the last upload at once, and the notebook would send it a second time.
- When archive.org refuses an upload, step 4 does not send it again in the same session. A later session knows about the
  refusal only with step 3. Step 6 is where you decide about it.
- An upload that was cut off goes on in the collection where it began, also when you choose another one. The notebook warns
  you: what began in `test_collection` is deleted there, so keep the original.
- After a question for robots the notebook leaves the site alone and says how long. Do not look for a way around it.
- archive.org deletes what is in `test_collection` after about 30 days.
- Google forbids file hosting, web servers, remote proxies and several accounts to get around limits on Colab. This
  notebook has none of that, and it does not keep an idle session alive.

SHA-256 of the program: `[[checksum]]`

## Checklist for the first test on the real Colab

The notebooks were tested with a copy of Colab, not with Google's own. Take one short video of your own that you do not
need to keep, and leave the collection at `test_collection`.

- [ ] Step 1 with the file in the folder view ends with "Ready" and the version.
- [ ] Step 2 says that the keys are loaded. No key is visible on the page or in the list of variables (`{x}`, on the left).
- [ ] Step 3 with `keep_list_in_drive`: Google asks for permission, and My Drive has the folder `YT2Aorg`.
- [ ] Step 4 shows the plan. Without `dry_run` it uploads the video, and the link opens the item on archive.org.
- [ ] Step 4 once more says that the video is on archive.org already, and uploads nothing.
- [ ] While a second, longer video is uploaded, choose *Runtime > Disconnect and delete runtime*. In a new session steps 1, 2,
      3 and then 4 with an empty links field and without `dry_run` finish that upload.
- [ ] Step 1 in another session with `my file in Google Drive` finds the program there.
- [ ] If YouTube asks for a bot check, step 4 says how long to wait. That is expected on Google's computers.
