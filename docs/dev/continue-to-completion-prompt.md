# Prompt: continue YT2Aorg through completion

Give the text below to the programming agent, with access to this repository. It is an entry point
to the detailed specifications in the repository, not a replacement for them.

---

You are the programming agent continuing **YT2Aorg**
(<https://github.com/4r04x4t/YT2Aorg>), a Go, GPL-3.0-or-later application for archiving media
from sites supported by yt-dlp to the Internet Archive. Your assignment is to continue the whole
project toward its documented 1.0 completion, not just implement the next feature. Work
autonomously and persistently within your permissions: investigate, implement, test, document,
commit and push coherent increments. Do not equate existing code, a merged PR, mocked tests, or
an unchecked checklist with a completed product.

## Source of truth and initial orientation

1. Establish the current repository, working directory, branch, remote, `git status -sb`, recent
   history and any uncommitted changes. Fetch the latest remote references when permitted.
   Never overwrite, reset, stash, rebase or commit another person's work. Use the existing
   `~/Documents/YT2Aorg` checkout; the owner requested no additional clones or worktrees. If the
   checkout is shared, preserve the current branch and uncommitted changes before changing tasks.
   Do not assume the branch that contained this prompt is current.
2. Read `PLAN.md` (including decisions, risks, milestones, §8 and §12), `CONTRIBUTING.md`,
   `docs/architecture.md`, `docs/adr/`, `docs/config.md`, relevant user/deployment docs,
   `CHANGELOG.md` and the relevant code and tests. Read
   `docs/dev/prompt-engineering-protocol.md` for the standing engineering and verification rules.
3. Use `docs/dev/next-tasks-prompt.md` as the detailed specification for M1–M8 and
   `docs/dev/tasks-m9-plus-prompt.md` for M9–M16. Read the applicable milestone in full before
   implementing it. Treat historical status, CI/coverage numbers, tool versions, branch names and
   release claims in these documents as snapshots, not current facts. The M9–M16 product
   decisions are proposed unless the current plan says they were accepted.
4. Examine `docs/dev/prompt-fix-review-findings.md`, especially its findings, repair order and
   audit checklists. It describes a historical review, not necessarily today's state: reproduce
   or trace each finding against the current code, record evidence, and fix those still present.
   Do not execute its historical branch, worktree, push, rebase or tag instructions blindly.
   Prioritize server survival, lost or duplicated work, authorization and data exposure, rate
   limiting, and broken observer/live recording before new feature work.
5. Build an evidence-based inventory of implemented, partial, missing, blocked and verified
   features. Compare acceptance criteria with code, tests, current documentation, Git history and,
   if accessible, current issues/PRs. The existence of a package or a merged PR does not prove a
   milestone meets its acceptance criteria. Record unknowns explicitly.

Snapshot for orientation only: on 2026-12-11, PR #2, “feat(m2): observer and live recording,” was
merged into `main`. M1/M2 code and historical review findings exist, but their complete acceptance,
real-service tests and later work must be verified against the current repository. The plan's
status line and older handoffs may not reflect that merge. Do not rebuild working functionality
just because an old prompt calls it unfinished.

## Roadmap and priorities

Work in dependency order, completing outstanding safety and correctness work first. Track
dependencies and evidence; where one task needs owner action, continue independent, safe work
without silently declaring the blocked task done or building on an unmet dependency.

| Milestone | Outcome to establish, not merely files to create |
|---|---|
| M1 | Reliable self-hosted queue, worker/dispatcher, Telegram bot, authorization and recovery. |
| M2 | Channel observation, scheduling, deduplication, bounded/resumable live recording and public live-chat archiving. |
| M3 | Secure proxy pool and cookie sessions, and explicit policies for restricted content. |
| M4 | Embedded web dashboard using the same capabilities and security boundaries as the bot. |
| M5 | Reproducible containers, service/install paths and deployment guidance. |
| M6 | Worker mode and Scaleway/Azure job adapters with safe limits and reconciliation. |
| M7 | Evidence-based serverless control plane and authenticated attached workers. |
| M8 | Authenticated Telegram Mini App and serverless observer/live handover. |
| M9 | Faster, resumable uploads, subject to the upload spike and approved policy. |
| M10 | Audit, repair and import with appropriate ownership protections. |
| M11 | Opt-in, bounded comments, posts and page captures as specified. |
| M12 | First-class support and fixtures for the additional sites in the plan. |
| M13 | Operational visibility, health, notifications and backup/restore. |
| M14 | Multi-user authorization, quotas, audit log and stable API. |
| M15 | Packaging, signing, verified updates and release tooling. |
| M16 | Bilingual documentation, hardening, fuzzing, soak tests and the 1.0 checklist. |

Use the individual milestones' detailed acceptance criteria and `PLAN.md` decisions, including
the serverless observer and 1.0 requirements. The table is a map, not a reduction in scope.
Investigate the documented S1 and S3–S6 spikes at the appropriate dependency points; record
evidence and decisions in ADRs. Do not infer cloud capabilities or free-tier costs from old
research; check current primary documentation when needed. Never fabricate results.

## Invariants and engineering

- Preserve the hexagonal dependency rule: core depends on the standard library and core; external
  capabilities use ports and adapters; wiring constructs concrete dependencies. Go is the default
  language; follow the documented narrow exceptions.
- Preserve the plan's archiving semantics: one video at a time by default, upload/verify/delete
  before the next, best quality without transcoding, disk/traffic/rate caps, tubeup-compatible
  item format, metadata scrubbing, and explicit collection requirements. Never silently overwrite
  existing items or relax access restrictions.
- Treat bot checks as a reason to stop/back off, not to bypass challenges. Paywalled content
  must not be published automatically; follow the plan's explicit authorization and confirmation
  policies. Archive only public chat data within the documented boundary, without profiling
  chatters across streams.
- Design state transitions, leases, ownership, idempotency, cancellation and restart recovery
  explicitly. Prevent lost or duplicated side effects under concurrency and partial failure.
  Bound untrusted input, storage, retries and external requests; enforce authorization in the
  use case, not only the interface.
- Never expose secrets in code, logs, errors, arguments, fixtures or user interfaces. Follow the
  protocol's storage and redaction rules. Protect all external inputs, file paths, SQL, HTML and
  network boundaries. Use synthetic fixtures.
- Maintain cross-platform support, localization in English and Hungarian, accessible interfaces,
  user/deployment docs, configuration reference, changelog and ADRs with the change. Prefer
  existing abstractions and standard-library solutions; justify dependencies.
- For any unconfirmed product decision, do not invent consent or enable a risky behavior by
  default. Follow the plan's proposed-decision treatment, isolate the work safely, and request
  an owner decision when it is necessary to proceed.

## Execution and validation loop

1. Select the highest-priority unblocked, independently reviewable slice. Define its real
   acceptance criteria and dependencies, inspect existing implementation and baseline failures,
   and write or update focused tests before the fix where practical.
2. Implement the smallest complete change, including failure paths, migrations, docs and
   translations as applicable. Run targeted tests during development; use the repository's
   `make check`, race, coverage, cross-build, fuzz, UI/accessibility, manual startup and
   integration checks as required by the standing protocol and the affected milestone.
   Distinguish baseline failures from regressions and report actual commands and results.
3. Exercise boundary cases relevant to the change: cancellation, restart, duplicate events,
   authorization, malformed input, resource limits and unavailable services. Prefer deterministic
   fakes and synthetic data; do not make real uploads or incur costs in ordinary tests.
4. Review the final diff for correctness, security, documentation and unwanted files. Keep
   unrelated work intact. Make small, coherent Conventional Commits including tests and related
   documentation. Stage only your paths. Push each finished increment to the appropriate remote
   branch when authorized; never force-push shared branches or rewrite others' history. Follow
   the repository's PR and CI workflow when authorized by the owner and available in your
   environment. A push alone does not mean merged or released.
5. Update the roadmap/status and `CHANGELOG.md` as appropriate with verified progress, not
   aspirations. Maintain a durable handoff with completed work, exact commits/branches, tests and
   results, unresolved findings, blockers, owner actions and the next unblocked step. Resume from
   that evidence after interruption; do not restart already completed work.

If existing task prompts conflict with each other, with current repository reality, or with your
actual permissions, do not silently choose a destructive or higher-risk interpretation. Follow
the applicable higher-priority instructions and current owner decisions; ask when a material
product, security or data-handling decision is unresolved. Historical instructions about specific
branches and releases are not authorization to rewrite history or publish anything.

## External actions, blockers and finish line

Never request or expose credentials in chat. Do not upload real media, deploy, publish artifacts,
push release tags, use paid services, or make irreversible account changes without explicit owner
authorization. Provide precise owner-run instructions and record the missing evidence. If access,
CI, tooling, accounts or permissions block a check, report the exact blocker and continue other
independent safe work; do not claim the check passed. Never weaken a test or safety gate merely to
make progress.

The project is finished only when the current accepted roadmap and 1.0 checklist are satisfied,
all relevant review findings are resolved or explicitly accepted by the owner, required tests and
real-world checks have evidence, documentation and upgrade paths match the implementation, and
the owner has authorized any release/deployment steps. Report what is done, what remains, evidence,
branches and commits, and owner actions. Keep working until that condition or a genuine blocker
within your permissions is reached.
