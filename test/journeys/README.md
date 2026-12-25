# Journey tests

These tests use the finished `yt2aorg` program the way a person does: they run commands, start and
stop the server, and write to the bot. yt-dlp and ffmpeg are the real ones. archive.org, YouTube,
Telegram and GitHub are copies inside the test.

```bash
go test -count=1 -v -timeout 40m -tags journeys ./test/journeys
```

- `-count=1` is required. Go would otherwise store a pass and repeat it after the program has changed,
  because it knows only the files of this directory. Without it the tests refuse to run.
- `-v` shows what the programs printed and which journeys were skipped. The last lines name the known
  defects that are still there. Without it Go prints only `ok` for a pass.
- `-timeout 40m` is needed for all of them together, which take about 12 minutes on six cores. Go stops
  tests after 10 minutes otherwise.
- `-run TestTelegramBot` runs one journey.

Most of them take one to three minutes, and four when the end of a Twitch stream has to be believed. Every
journey runs in a computer of its own, so they run side by side.

## What is needed

- Linux that lets ordinary users create namespaces. Ubuntu 24.04 and newer, also on GitHub's
  runners, need `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`.
- `yt-dlp` and `ffmpeg` 5.1 or newer (with libx264) on the `PATH`. yt-dlp has to be the Python
  version, from a package manager or `pipx`. The standalone program has its certificates built in and
  refuses the ones of the test. `pip install --user` puts it into your home directory, and the user in
  the journeys has another one.
- For the Google Colab notebooks, a Python with the package `ipykernel`. `YT2AORG_JOURNEYS_JUPYTER` names
  it when it is not `python3`. Colab's own versions are best:
  `pip install ipykernel==6.17.1 ipython==7.34.0 jupyter-client==7.4.9` in a virtual environment.

When something is missing, or on another system, `-v` skips the tests and says why. Without `-v` nobody
would see that, so the command fails. With `YT2AORG_JOURNEYS_REQUIRED=1`, which is meant for CI, it
always fails. `go test ./...` without the tag ignores this directory.

The program is built from this source tree. `YT2AORG_JOURNEYS_BINARY=/path/to/yt2aorg` tests another
one, for example the one from a release archive. `YT2AORG_JOURNEYS_SOURCE=/path/to/tree` takes the
installer and the notebooks from another source tree. `YT2AORG_JOURNEYS_COLAB=/path/to/colab-build` tests the notebooks and the
program of a folder that `make colab` has made.

## How nothing gets out

Each test starts itself again in new user, network, mount and process namespaces. The only network
interface in there is loopback. `/etc/hosts` and the trusted certificates are replaced inside, so
`https://archive.org` leads to the copy. The program needs no setting or hook for that, and it is the
same file that users get. Before a journey begins, the test checks that there is no route to another
computer and that no other name resolves. When a journey ends, the kernel stops every program that it
started. Of your environment variables only `PATH` gets in, so proxies and XDG directories do not
matter.

| File | Contents |
|---|---|
| `main_test.go`, `sandbox_test.go`, `authority_test.go` | Start in the sandbox, names, certificates |
| `world_test.go`, `program_test.go`, `media_test.go` | The user's disk, running commands, test videos |
| `archive_test.go` | archive.org: late listings and checksums, `503 SlowDown`, the spam check, items without files |
| `site_test.go`, `channel_site_test.go`, `live_site_test.go`, `chat_site_test.go` | YouTube videos, channels with their feed, live streams, chat replays; `videos.example` for any other site |
| `twitch_site_test.go`, `twitch_live_site_test.go` | A Twitch channel with past broadcasts, their chat and a running stream |
| `twitch_media_test.go`, `twitch_item_test.go`, `twitch_checks_test.go` | Its film, whose every picture and second of sound is numbered; what counts as archived; tests of that check |
| `kept_test.go` | Downloads that Twitch cannot replace, the advice after a bot check, a refused collection |
| `twitch_test.go`, `twitch_live_test.go`, `twitch_loss_test.go` | The journeys of Twitch; the last file has those about what would be lost for good |
| `telegram_test.go`, `github_test.go`, `project_test.go` | Bot API with long polling; the releases that `setup` installs; the installer, source and release of YT2Aorg |
| `jobs_run_test.go` | `jobs run` without a server, and the move of its queue to another computer |
| `colab_test.go`, `testdata/colab` | Google Colab: machines that vanish, Secrets, Google Drive, and a real Jupyter kernel for the notebooks |
| `colab_build_test.go` | The folder of `make colab`: a program from a file, good or not, and an upload that the spam check refuses |
| `colab_care_test.go` | What would cost people a video or send it twice: a trial that goes on elsewhere, two sessions, a lost Drive, a changed program |
| `item_test.go`, `recording_test.go` | What counts as archived: files, metadata, playback, privacy, every picture of a stream |
| `routes_test.go`, `wireguard_test.go`, `openvpn_test.go` | Downloads through proxies, a WireGuard server inside the test, and a real OpenVPN server in a network of its own (skipped without `openvpn`); what happens when they fail |
| `fakes_test.go`, `checks_test.go` | Tests of the copies and of those checks |
| all other files | The journeys |

`testdata/plugins` holds a yt-dlp plugin. It replaces only the part of yt-dlp's YouTube extractor that
reads the web page and runs the player. Whether yt-dlp still understands the real YouTube is therefore
not tested here. Twitch needs no plugin: yt-dlp's own Twitch extractor asks copies of the addresses that it
knows, so an update of yt-dlp that no longer understands them is noticed.

## Known defects

A journey also checks what does not work yet:

```go
w.defect("name", "what is wrong for the user", func() error { ... })
```

While the check fails, the journey goes on and `-v` shows a line `KNOWN DEFECT`. As soon as the check
succeeds, the journey fails with `KNOWN DEFECT FIXED`. Then replace `w.defect` by an ordinary check. Do
not weaken a check to make it pass. A job that says "done" although the item is not complete is never a
known defect: `w.archived` fails the journey then.

## Adding a journey

```go
func TestSomething(t *testing.T) {
	journey(t, 5*time.Minute, func(w *world) {
		w.site.publish(video{id: "elevenChars", title: "A title"})
		w.saveKeys(secretKey)
		w.expect("archive", w.must(0, "archive", watchURL("elevenChars")), "1 done")
		checkItem(w, "youtube-elevenChars", "elevenChars")
	})
}
```

The first argument of `w.must` is the expected exit code. Never stop at "done": `checkItem` looks at
what is on archive.org, `checkVideo` does so for a site other than YouTube, and `w.recordingError` for a
live stream.

`w.site.openChannel` creates a channel with a feed. `w.site.goLive` starts a stream of 24 seconds that
has already run for 8; the journey can `pause`, `resume` and `end` it. Every picture and every second
of its sound carries a number, so the check notices a part that is missing or there twice.

`w.startInTerminal` runs a program in a terminal of its own, for questions and for Ctrl+C. `w.endPause`
lets the hours of a pause after a bot check pass while the server is off.

`w.twitch.show` adds a past broadcast to the Twitch channel. Each shows another range of a film of two minutes,
so a mix-up is noticed. `w.goLiveOnTwitch` starts a stream; the journey can let it `standStill`, `goOn` and end.
`w.setFault` answers single requests instead of Twitch, for example with "too many requests".
`w.checkBroadcast` and `w.checkDirect` compare every picture, every second of sound, every message of the chat and
the reported gaps with what the channel showed.

Not there yet: scheduled streams, the chat of a running stream, comments, and a Shorts or Live tab.
