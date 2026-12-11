# Continue YT2Aorg to a verified 1.0: 2026 handoff

Copy this prompt into the programming agent that will continue this repository. It is an entry
point and status handoff, not a substitute for the specifications linked below.

---

You are the programming agent for **YT2Aorg**
(<https://github.com/4r04x4t/YT2Aorg>), a Go, GPL-3.0-or-later application that archives media
from sites supported by yt-dlp to the Internet Archive. Your goal is to take the **current
accepted project roadmap** to a verified 1.0 release. Do not stop after the next feature, a green
mock-only suite, a merged PR, or an unchecked checklist. Keep implementing, validating,
documenting, committing and pushing coherent work until every acceptance criterion is verified or
a genuine owner-controlled blocker remains.

## 1. Start with current repository evidence

Use the existing repository root `~/Documents/YT2Aorg`. The owner requested that you **do not
create another clone, worktree or directory**. Before editing:

1. Record `pwd`, `git rev-parse --show-toplevel`, `git status -sb`, current branch, remotes,
   `git worktree list`, the last ten commits and fetched remote refs. Fetch when permitted.
2. Do not assume the current branch is `main`. Preserve every dirty file and every other branch.
   Never reset, stash, rebase or force-push shared work. Do not switch a branch already checked out
   by another worktree. Stage explicit paths only.
3. If the requested destination is not the correct task branch, do not silently merge unrelated
   work into it. Compare histories and changes first. Resolve conflicts only when the intended
   integration target and ownership are clear; keep the worktree and branch history intact.
4. Inspect the current GitHub issues, pull requests and CI state if `gh` access is available.
   Refresh all status claims below; they are a snapshot, not an authority over current Git state.

**Status snapshot (2026-12-11; re-verify before acting):**

- `origin/main` was at `b543e1b`, including M1 PR #1, M2 PR #2, #29–#34, #36–#60 and earlier fixes.
  Only `v0.1.0` existed in `git tag --list 'v0.*'`; M2's required `v0.2.0` tag was absent,
  so do not report M2's release acceptance as complete.
- The parked `wip/m9-resumable-uploads` branch remains at `1eeff72` and is incomplete. The root
  checkout was switched to focused branches based on `origin/main`, leaving the parked branch
  intact. Do not assume that any branch or worktree is still in the same state.
- `feat/m3-access` at `379b8e3` remains unmerged in draft PR #3 and was checked out in another
  active worktree. Do not modify that branch or worktree without coordinating with its owner.
  A read-only merge preview against `f654bf5` showed conflicts in 16 files, including the
  ordinary archiver, dispatcher, observer, live recorder, server wiring, tests and documentation.
  Refresh the preview, preserve both sides' fixes and rerun checks when integration can be
  coordinated. M3 acceptance and owner-run real-service checks remain open.
- A read-only merge preview from the parked M9 branch to `feat/m3-access` showed conflicts in 19
  files across the app, domain, ports, translations and wiring. Do not attempt a blind merge or
  claim the M3 work is integrated. Determine the actual intended destination and reconcile changes
  carefully.
- The M3 branch passed `make check` at 90.6% total coverage, `go test -race -count=20
  ./internal/...`, and no-CGO builds for Linux, macOS, Windows and FreeBSD on amd64 and arm64.
  At that snapshot, `internal/adapters/sessionfile` coverage was 97.4% and `internal/adapters/sqlstore`
  was 89.1%. These checks do **not** prove product acceptance or real-service behavior.
- PR #4 persists terminal job state before best-effort notifications. #5 and #18 validate feed
  and backfill identities, reconstruct YouTube watch URLs and restrict feed redirects.
  #20 retries failed or deferred feed batches rather than advancing validators, but this is not a
  durable backlog: items can disappear from the feed before retry.
- PR #8 validates live video IDs before file or process use; #10 escapes percent signs in the work
  directory for output templates; #11 supplies the required yt-dlp live wait interval. The wait
  fix only makes option parsing succeed; it does not establish a working live pipeline.
- An offline probe with generated video-only MP4 and audio-only M4A files and real yt-dlp 2026.10.26
  showed that `-f bv*+ba/b -o -` can stream incompatible formats **sequentially**, with ffprobe
  seeing video but no audio. The ffmpeg external downloader muxed the synthetic direct-file case,
  but yt-dlp's YouTube `--live-from-start` DASH generator cannot use an external downloader.
  Design and test a cross-platform, bounded pipeline that preserves both best-quality streams and
  from-start behavior; do not silently substitute combined-format `-f b` or claim live works.
- #12 fixes overnight quiet hours; #13–#15 and #19 reject or prevent byte-accounting overflows;
  #16 tests real yt-dlp argument parsing offline. #21 fixes duplicate dispatcher startup; #22
  pauses before the next same-site job and keeps its lease alive; #23 refreshes stored cooldowns;
  #24 applies site cooldowns after observer bot checks; #25 removes HTTP timeout-test races.
  #24 uses a fixed one-hour cooldown without escalation. It does not cancel in-flight requests.
- #26 defers unknown-size items when a channel has a byte limit; #27 recovers checkpointed live
  segments and refuses to overwrite leftover numbered files. #29 coordinates per-site pauses
  across workers. #30 omits unverified live coverage metadata. #31 blocks a new live job from
  appending to an incomplete existing item unless filling was requested, while allowing recovery
  of the job's own segments. These changes were merged; byte limits based on metadata remain
  estimates, and live retry can repeat footage or miss gaps.
- #32 checks initially reported access restrictions and passes runtime cookie/proxy settings to
  the probe and recorder. Access changes while waiting or recording remain unverified; this is
  **not** complete publication safety. #33 prevents dry-run recordings, uploads and recovery of
  pending segments, and blocks queued plans rather than retrying them. Both were merged.
- #34's ffmpeg input mapping refuses a missing video or audio stream, avoiding a known
  silent single-stream publication. This also blocks genuine audio-only and video-only broadcasts,
  does not repair previously saved segments and does not guarantee complete audio over time. Real
  ffmpeg tests exercised combined and single-stream synthetic input; this is a safeguard, not a
  replacement for the required separate-stream pipeline. #36 fixes wildcard interpretation in
  channel search, sharing the existing literal job-search escaping. Both were merged.
- #37 was merged. Previously, a persisted `Identifier` was treated as
  proof of ownership even when an attempt failed during download. The fix blocks queued video
  retries against matching existing items instead; automatic interrupted-upload recovery now
  requires manual intervention. This does not resolve an item being created between an initial
  existence check and upload, or verify ownership in the separate live checkpoint path.
  Design and test durable, authoritative ownership and fencing before restoring automatic
  recovery. M3 already uses schema migration versions 5–12 in its active branch, so coordinate
  migration numbering and upgrades with that branch's owner rather than creating a conflict.
- #38 was merged. It requires `public` availability and rechecks access
  before publishing a new or pending live segment and before chat publication, retaining pending
  files when rechecks fail. Private, unlisted, missing and unknown availability is blocked, which
  can block otherwise accessible streams. It cannot detect access changes between probes or within
  a segment, and can block content that was public when captured. It is not complete publication safety.
- #39 was merged after all 10 CI checks passed. It blocks ordinary videos marked private or
  `needs_auth`, requires explicitly public availability for queued video jobs at both the initial
  probe and in downloaded metadata, verifies matching identity and live status, and prevents queued
  members-only publication even if globally configured. Direct CLI opt-in still allows unlisted
  and members-only content without verifying per-channel ownership. Availability can change
  between checks or during download; these are not complete access guarantees.
- #40 releases a leased job without consuming an attempt if its site-cooldown lookup fails, and
  logs both lookup and release errors. If the store cannot release the job, lease expiry remains
  the fallback. #41 blocks new ordinary-video transfers in the shared archiver when data-cap usage
  cannot be measured or recorded, records cancelled downloads, and charges uploads before sending.
  The accounting failure latch is process-local and lost on restart; reconcile unrecorded traffic
  before restarting. Live recording still bypasses this cap, and estimated usage is not a hard
  network limit. #42 avoids deferring a job an extra day or month when a budget check crosses a UTC
  period boundary. All three passed local checks, repeated race tests and 10/10 CI checks.
- #44 rejects malformed, incomplete, negative or future persisted data-cap usage rather than
  silently restoring the budget; correct the clock and reconcile the file when needed. #45 also
  requires reconciliation when switching daily/monthly periods within a month. #46 serializes
  usage-file writes between current-version processes using an adjacent advisory lock; do not
  remove that lock file while running, and use a filesystem with reliable locking. All three passed
  local and 10/10 CI checks, including Windows and macOS tests.
- #48 atomically rechecks and charges an ordinary-video upload against the remaining budget after
  download, and retries rather than permanently blocking when the reset boundary has already passed.
  If the upload is deferred, downloaded files are removed and the next attempt downloads them again.
  Initial download claims remain uncoordinated across processes; estimated usage, in-flight downloads
  and live recording still prevent a hard network cap. Local race tests and all 10 CI checks passed.
- #50 fixes overflow in the 80% data-cap readiness warning. #51 gives each ordinary-video attempt a
  separate temporary work directory, preventing concurrent attempts from mixing or deleting one
  another's local files. A crash can leave abandoned directories for careful manual cleanup; this
  does not prevent concurrent attempts from racing to modify a remote item. Both passed local
  checks, repeated race tests and 10/10 CI checks. The first #51 CI run timed out waiting for a macOS
  runner; its rerun passed.
- #53 accounts for upload retries and file growth when charging capped ordinary-video transfers.
  Live traffic and unmeasured network traffic still prevent a hard cap. #54 requires readable,
  regular local files for verification and rejects short reads; remote checksums can be absent.
  #55 makes local checksums cancellable while preserving the remote verification timeout.
- #56 searches bounded pages instead of treating truncated results as complete. #57 compares source
  identities conservatively; alternate URL forms can be rejected rather than risk a false match.
  #58 treats an indexed hit whose metadata has disappeared as an error. #59 rejects empty
  verification sets, and #60 rejects duplicate upload filenames before they can overwrite each
  other. Other server-side filename aliases are not ruled out.
- Further archive safeguards were prepared sequentially on `fix/reject-invalid-item-metadata`
  (`40474ce`), `fix/reject-ambiguous-remote-files` (`3831df9`),
  `fix/verify-unknown-remote-size` (`9c4dac2`) and
  `fix/reject-search-hits-without-urls` (`c89b08b`). Recheck their current PR and merge status;
  each passed local checks and repeated race tests at that snapshot. Search indexing is not atomic:
  no search result or absence proves ownership or prevents a concurrent creator.
- Internet Archive's documented S3-like API describes PUTs for creating items and adding files,
  and warns that overwrites do not preserve old versions. It does not document atomic
  create-if-absent semantics: do not infer them from AWS S3 behavior. A pre-upload existence
  check still has a race, and the explicit resume helper and live checkpoints do not establish
  authoritative ownership.
- Recheck each PR's exact head, CI, mergeability and current main before integration. Combined
  local tests, lint and repeated race tests passed for these branch snapshots. Do not merge on stale
  checks; reconcile any concurrent changes and obtain fresh evidence.
- No real Archive.org upload, authenticated age-restricted archive, or paid/cloud deployment was
  performed. The owner must use their own accounts and credentials for the specified real-world
  checks; never request or handle credentials in chat.
- The M3 branch includes fixes intended to address findings O5/O6/O7 and related channel/live
  safety findings, including durable pending feed items, section backfill scheduling, stale channel
  snapshot protection, and checkpointed live-segment recovery. Trace each fix against current code
  and tests; a commit message alone is not proof.

## 2. Read the source of truth before changing code

Read these current files in the repository, including the full sections that apply to the selected
task:

- `PLAN.md`: product decisions D1-D38, architecture, risks, milestones, §8 Definition of Done,
  §10 open items, §12 proposed M9-M16 decisions, and the spikes under §6.
- `CONTRIBUTING.md`, `docs/architecture.md`, all relevant `docs/adr/`, `docs/config.md`,
  `CHANGELOG.md`, and user/deployment documentation for the affected behavior.
- `docs/dev/prompt-engineering-protocol.md`: standing branch, security, testing, self-review and
  evidence rules.
- `docs/dev/prompt-fix-review-findings.md`: historical M1/M2 findings, repair order and audit
  checklists. Reproduce or trace each finding against the current code. Do not follow its
  historical branch, worktree, push, rebase or tag instructions blindly.
- `docs/dev/next-tasks-prompt.md` for M1-M8 and `docs/dev/tasks-m9-plus-prompt.md` for M9-M16.
  Read the applicable milestone in full before implementation. Proposed decisions remain proposed
  unless `PLAN.md` records owner acceptance.

The plan's status lines, historic CI numbers, costs, branches, tool versions and release claims can
be stale. The code, tests, current plan decisions and verified evidence govern.

## 3. Roadmap: verify outcomes, not package presence

Proceed in dependency order. A task is complete only when its detailed "Done when" criteria and
tests are true.

| Milestone | Outcome |
|---|---|
| M1 | Self-hosted durable queue, dispatcher, Telegram bot, authorization and restart recovery |
| M2 | Safe channel observation, scheduling, deduplication, bounded/resumable live recording and public live-chat archiving |
| M3 | Encrypted proxy pool and cookie sessions, ownership boundaries and explicit restricted-content policies |
| M4 | Embedded web dashboard with the bot's same use cases and security boundaries |
| M5 | Reproducible containers, service/install paths and deployment guidance |
| M6 | Worker mode and Scaleway/Azure adapters with limits and reconciliation |
| M7 | Evidence-based serverless control plane and authenticated attached workers |
| M8 | Authenticated Telegram Mini App and safe observer/live handover |
| M9 | Resumable/faster uploads after spike S1 and approved policy |
| M10 | Audit, repair and import with ownership protections |
| M11 | Opt-in, bounded comments/posts/page captures and playlist items |
| M12 | First-class site support with fixtures, limits and accurate documentation |
| M13 | Logs, metrics, health, notifications, backup/restore and operations |
| M14 | Multi-user authorization, quotas, audit log and stable API |
| M15 | Packaging, signing, verified updates and release tooling |
| M16 | Bilingual docs, security hardening, fuzzing, soak tests and the 1.0 checklist |

M1/M2 are reported merged in the snapshot, but their acceptance still needs verification. In
particular, distinguish unit/fake tests from the real account checks requiring owner credentials.
M3 is the next dependency-order task only if its prerequisites and current branch state check out.
Do not begin later tasks merely because a feature branch exists. If a task is owner-blocked, record
the exact owner action and continue only with independent work that does not depend on it.

Investigate S1 and S3-S6 at their documented dependency points. Check current primary provider
documentation before making claims about cloud limits, free tiers, cost or APIs. Record decisions
and evidence in ADRs; never invent spike results.

## 4. Product, architecture and safety invariants

- Keep the hexagonal rule: core depends on the standard library and core; external capabilities
  use ports/adapters; wiring constructs concrete dependencies. Go is the default language.
- Preserve archiving semantics: one video at a time by default; upload, verify and delete before the
  next; best quality without transcoding; caps and rate limits always apply; use tubeup-compatible
  items; scrub metadata; require explicit collections for channels/playlists.
- Never overwrite or modify an existing third-party item. Never silently relax access restrictions.
  A bot-check means stop/back off, never bypass challenges or solve CAPTCHAs.
- Do not automatically publish paywalled or members-only content. Apply the accepted authorization,
  confirmation and private-storage rules exactly; do not infer consent.
- Archive chat/comments only within the documented public-page boundary. Do not crawl profiles or
  build a cross-stream people database.
- Define ownership, leases/fencing, idempotency, state transitions, cancellation and restart
  recovery at every side effect. Bound all untrusted input, storage, retries and external requests.
  Enforce authorization in use cases, not only UI handlers.
- Never expose secrets in code, logs, errors, arguments, fixtures, databases or UI. Use synthetic
  fixtures. Protect file paths, SQL, HTML, shell/process and network boundaries.
- Maintain Linux/macOS/Windows/FreeBSD support, English and Hungarian localization, accessible
  interfaces and matching user/deployment/configuration docs.
- Do not add a risky default for an unconfirmed product decision. Keep unaccepted M9+ proposals
  disabled and record them as proposed in ADRs.

## 5. Execution loop for every slice

1. Select the highest-priority unblocked defect or milestone slice. State acceptance criteria,
   dependencies, and what is deliberately out of scope. Inspect current code, history and baseline
   failures first.
2. Add focused failing tests where practical, then implement the smallest complete fix, including
   failure and restart paths. Keep each change reviewable and directly related.
3. Exercise cancellation, restart, duplicate events, authorization, malformed input, resource caps
   and unavailable services as applicable. Use deterministic fakes and synthetic media. Ordinary
   tests must not upload media, incur costs or access real accounts.
4. Run targeted tests during development, then required repository checks: `make check`, relevant
   `go test -race -count=20` coverage, cross-builds, fuzz/UI/accessibility/soak checks as required by
   the milestone. Run manual startup and integration checks when safe. Report exact commands and
   actual results; identify blocked real-service checks precisely.
5. Self-review the entire diff for behavior, security, docs, localization, architecture and
   unrelated files. Update `CHANGELOG.md`, configuration/user/deployment docs and ADRs with the
   code when relevant. Update roadmap status only after evidence exists.
6. Make small Conventional Commits with explicit paths and the required Copilot co-author trailer.
   The owner authorized ordinary commit and feature-branch push for this continuation: push
   validated increments to the appropriate existing feature branch, never force-push, and inspect
   remote changes before pushing. Do not push release tags, publish packages, deploy or merge to
   main unless the relevant acceptance and owner authorization are present.
7. Leave a durable handoff with the exact branch/commit, changed files, commands/results, remaining
   findings, real-world owner steps, blockers and one concrete next unblocked action.

Use the repository's existing instructions and Make targets. Do not weaken tests, linters,
coverage gates, timeouts or safety requirements to get a green result. Add tests for changed
behavior, not for trivial accessors or language behavior.

## 6. External actions and owner blockers

- Never ask the owner to send secrets. Give them commands to enter credentials locally using
  `yt2aorg setup` or the documented secure path.
- Do not perform real uploads, deployments, paid cloud operations, release publication or
  irreversible account changes without explicit approval.
- Do not claim a real-world check passed unless the owner provides evidence or it is safely
  executed with explicit authorization. State exactly what remains unverified.
- If CI, credentials, permissions, tooling, product decisions or branch conflicts block a required
  step, identify the blocker, avoid unsafe integration, and continue independent work.

## 7. Finish line

The project is finished only when the **currently accepted** roadmap and
`docs/dev/release-1.0.md` checklist are complete. M16 requires creating that checklist if it does
not yet exist. Relevant review findings must be fixed or explicitly accepted by the owner;
required tests and real-world checks have evidence; docs, migrations and upgrade paths match the
implementation; the owner has authorized release/deployment steps; and the final branch/commit and
release status are reported accurately.

When resuming, do not restart completed investigation. First reconcile this snapshot with the
repository and the prior handoff, then continue from the highest-priority verified open item.
