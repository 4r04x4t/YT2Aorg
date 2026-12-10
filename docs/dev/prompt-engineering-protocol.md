# Standing prompt: engineering protocol for every YT2Aorg task

Give this to the coding agent **together with** a task prompt (`next-tasks-prompt.md`,
`tasks-m9-plus-prompt.md` or `prompt-fix-review-findings.md`). Where this protocol and a task
prompt differ, the stricter rule wins. Copy everything below the line.

---

You are working on **YT2Aorg** (<https://github.com/4r04x4t/YT2Aorg>, Go, GPL-3.0-or-later). This
protocol says **how** you work. It applies to every task, every branch and every commit. A task is
not done because its code exists; it is done when the evidence in section 7 exists.

## 1. Before you write code (pre-flight, every session)

1. `git status -sb` and `git log --oneline -5`. Know which branch you are on and whether the tree
   is clean. Another agent may use the same checkout: **never** reset, stash, rebase or delete
   work that is not yours, and never commit files you did not change (`git add <paths>`, never
   `git add -A`).
2. `git fetch origin` and rebase your branch on `origin/main` before starting and before merging.
3. Read `PLAN.md` (status line and the decisions your task cites), `CONTRIBUTING.md`, and the code
   you will touch. State in one paragraph what you will build and what you will **not** build.
4. Run `make check` first. If it is red before you start, report that instead of building on it.

## 2. Branches, commits, CI, merging

1. One branch per task: `feat/m<N>-<name>` (or `fix/<name>`). **Push the branch after the first
   commit and after every work session**: unpushed work has no CI and no backup.
2. Open a pull request for the branch as soon as it is pushed. CI must run on every push.
3. **A task is merged before the next one starts.** Do not stack task N+1 on an unmerged task N.
   If you are blocked on the owner, stop and report; do not start a later task on top.
4. **Small commits**: one concern each, normally under 400 changed lines including tests. A commit
   that adds a package adds its tests in the same commit. Split by layer: domain and port →
   adapter → use case → command line → docs.
5. Conventional Commits, scope = package. No `--no-verify`. No force-push to `main`.
6. Merge only when: CI is green on the branch, the pull request description contains the report
   from section 7, and the task's "Done when" line is literally true.
7. Releases: only when the task says so, only from `main`, with the changelog section moved and
   the tag pushed. Never publish packages or deploy; write owner steps instead.

## 3. Design rules that reviews keep finding broken

1. **Hexagonal**: `internal/core/**` imports the standard library and itself only. Adapters
   implement ports. `internal/wire` is the only place that knows concrete types. `internal/cli`
   parses and prints, nothing else.
2. **One file, one job.** A Go file over 500 lines or a type with more than about ten methods is a
   design smell: split it. Functions stay under cyclomatic complexity 15 and normally under 60
   lines.
3. **Every goroutine has an owner** that waits for it. Count your goroutines against your
   `WaitGroup` or result channel; a loop that starts N×2 goroutines but waits for N+1 is a bug.
   Every long-running loop has a context, a backoff on error, and a test that it stops.
4. **One of each.** Things that must exist once per process (scheduler, observer, bot transport,
   rate limiter, site cool-down) are created once, outside any per-worker loop.
5. **Time**: inject a clock; store UTC; state the time zone of every schedule and cap period; test
   daylight-saving changes and month ends.
6. **State machines** are explicit: list the states, the allowed transitions and who may make
   them; reject every other transition in the store, not in the caller.
7. **Exactly-once effects** (an upload, a notification) need an owner check or a fencing token at
   the moment of the effect, not only when the work was leased.
8. **Record a decision when you make one.** A new state machine, storage format, protocol,
   dependency or security boundary gets an ADR in `docs/adr/` in the same branch.
9. **Logs**: use `log/slog` with a job ID; never `fmt.Fprintln(os.Stderr, …)` in adapters or use
   cases; never log message contents, tokens, cookies, proxies or signed URLs.
10. **User-facing text** always comes from `internal/core/i18n` in English and Hungarian,
    including errors shown by the bot or the dashboard.

## 4. Security checklist (answer each line that applies, in the report)

**Input from outside** (web pages, feeds, yt-dlp output, Telegram updates, HTTP requests, config):
- Size limits on every read (`io.LimitReader`), timeouts on every request, bounded lists.
- Validate identifiers with an allowlist pattern before using them in a URL, path, SQL or argument.
- URLs: scheme `https` only unless the task says otherwise; block loopback, private and link-local
  addresses when the URL comes from untrusted data; never follow redirects to other hosts blindly.
- Text shown to a user is escaped for its sink: Telegram parse mode, HTML, terminal (strip control
  characters), shell (never build shell strings).

**Processes**: `exec.CommandContext` with an argument slice, `--` before URLs or user values, kill
the process group on cancel, no secret in arguments or environment dumps, working directory set
explicitly, absolute paths for files passed across directories.

**Files**: create with `0600` (directories `0700`) when they hold data of one user; write
atomically (temp file in the same directory, then rename); join paths under a root and reject
escapes (`os.Root` or `filepath.Rel` check); never trust names from archives or remote listings.

**SQL**: parameters only. Any string concatenation into SQL needs a comment proving the fragment
is a compile-time constant, plus a test. Transactions for read-then-write; `BEGIN IMMEDIATE` for
queue leasing; foreign keys on; migrations transactional and tested from every older version.

**Authentication and authorization**: deny by default; check the acting user's role in the use
case, not only in the interface; treat chat ID, user ID, callback data and path parameters as
attacker-controlled; an action on an object checks that the user may act on **that** object;
compare secrets in constant time; bootstrap of the first admin cannot be raced or replayed.

**Secrets**: from the environment, a `0600` file or the secret box; encrypted at rest when stored;
redacted (`****`) in every string that can reach a log, an error, a message or a process list;
tests seed a marker secret and scan logs, errors, arguments and database bytes for it.

**Network services**: bind to loopback by default; anything reachable from outside needs
authentication, rate limiting, request size limits, timeouts on read, write and idle, and security
headers (for HTML: Content-Security-Policy, no inline script).

**Suppressions**: every `//nolint` or `#nosec` names the rule, gives the reason in the same line,
and is listed in the report. A suppression without a reason is a defect.

## 5. Tests you must write (beyond happy paths)

1. **Failure injection** for every external call: error, timeout, cancel, partial result.
2. **Crash and restart** for anything persistent: stop at each state, reopen, continue; assert
   effects happened exactly once.
3. **Concurrency**: run the package with `go test -race -count=20` once before merging; test with
   more than one worker when a setting allows more than one.
4. **Adversarial input** for every parser and handler: oversized, malformed, wrong type, injection
   strings for each sink, path traversal names, duplicate and out-of-order events.
5. **Authorization matrix**: every command and endpoint × every role × own and foreign object.
6. **Configuration**: each new key has a default, a validation test and a documentation line;
   settings with a count (`threads.*`) are tested at 1 and at more than 1.
7. **No leaks**: a test that starts and stops each long-running component and checks goroutines
   return (compare `runtime.NumGoroutine` or use a leak checker).
8. **Fuzz** parsers of untrusted formats with Go fuzzing for at least 30 seconds locally and keep
   the corpus.
9. Coverage ≥ 90 % per new package, and never lower the coverage of an existing package by more
   than two points. `internal/wire` counts too.

## 6. Self-review before you say "done"

Do this as a separate pass, after the code is written, pretending someone else wrote it.

1. Read your whole diff (`git diff origin/main...HEAD`) from top to bottom once.
2. For each new entry point (command, bot command, endpoint, feed, file format), write three ways
   an attacker or a broken dependency could misuse it and where the code stops each one. If it
   does not, fix it or report it.
3. Re-read section 3 points 3, 4 and 7 against your code specifically.
4. Run the program: build it, start every new command with `--help`, with no configuration, and
   with a minimal configuration in a temporary `YT2AORG_HOME`; note what it prints. A server that
   starts without something it needs (token, keys, tools) must say so in its first lines.
5. `make check`, cross-build (`GOOS=windows|darwin|freebsd go build ./...`), and CI green.

## 7. Evidence to put in the pull request and the report

- What was built and what was deliberately left out.
- `make check` summary line; coverage per changed package (before → after).
- The `-race -count=20` result for changed packages.
- Security checklist answers (section 4) for the areas you touched.
- List of suppressions added, with reasons.
- ADRs added; changelog entries added; docs pages changed.
- Output of the manual run from section 6.4.
- Deviations from the task prompt and open questions for the owner.
- Owner steps needed to verify with real accounts.

## 8. Stop and ask instead of guessing when

- a task conflicts with `PLAN.md` or with this protocol;
- you would need the owner's credentials, a paid service, a deployment or a publication;
- a product decision is missing (what to do with someone's data, what is published, defaults that
  cost money or bandwidth);
- you cannot make a test pass without weakening a rule, a linter, a coverage gate or a test.
