# Contributing to YT2Aorg

Thank you for helping. This project keeps a strict quality bar from the first commit; the rules
below apply to every change.

## Setup

1. Install [Go](https://go.dev/dl/) 1.27 or newer and `make`.
2. Install the git hooks:

   ```bash
   make hooks
   ```

   This installs [lefthook](https://lefthook.dev) into `$(go env GOPATH)/bin`; make sure that
   directory is on your `PATH`.

## Everyday commands

| Command | What it does |
|---|---|
| `make build` | Build `bin/yt2aorg` |
| `make fmt` | Format the code |
| `make lint` | `go vet` + golangci-lint |
| `make test` | Tests with the race detector |
| `make cover` | Tests + coverage gate |
| `make check` | Everything CI runs |
| `make hooks` | Install the git hooks |
| `make tidy` | Check that `go.mod` and `go.sum` are tidy |
| `make snapshot` | Build release artifacts locally |
| `make web` | Build the web interface into `internal/adapters/web/dist`; commit the result (needs Node 24) |
| `make web-check` | Everything CI checks for the web interface, see [web/README.md](web/README.md) |
| `make release-check VERSION=x.y.z` | Check that this version can be tagged; publishes nothing |
| `go test -count=1 -v -timeout 40m -tags journeys ./test/journeys` | Use the finished program like a person does, against copies of all sites; Linux, see [its page](test/journeys/README.md) |
| `go run ./deploy/colab/notebook` | Write the Google Colab notebooks after a change of their [source](docs/deploy/colab.md#for-maintainers) |
| `make colab` | Make a [folder for Google Colab](docs/deploy/colab.md#without-a-published-version) with the program, so that it works without a release |

The tests of `internal/wire` start the server, which wants 1 GB of free space by default. Point
`TMPDIR` at a disk with more than that when `/tmp` is small.

## Definition of Done

A change is done when all of these hold:

1. **Test first.** Write a failing test, then the code. The commit contains both.
2. **Checks pass.** `make check` is green: `go mod tidy -diff`, `go vet`, golangci-lint
   (see [.golangci.yml](.golangci.yml)), `go test -race`.
3. **Coverage ≥ 90 %** for the packages under `internal/`. Thin adapters that wrap an external
   process or service may be listed in `.coverage-exclude`; they need integration tests
   (`httptest`, fake processes) instead.
4. **Changelog.** Every user-visible change adds an entry under `## [Unreleased]` in
   [CHANGELOG.md](CHANGELOG.md), in [Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/)
   format, in the right group: Added, Changed, Deprecated, Removed, Fixed or Security. Pull requests
   without an entry fail CI unless they carry the `skip-changelog` label (pure refactors, tests, CI).
5. **Documentation in the same change.** Exported identifiers have doc comments, and the matching
   page under [docs/](docs/) is updated when behaviour, configuration, commands or deployment change.
6. **Decisions are recorded.** A change to an architectural decision adds or supersedes an
   [ADR](docs/adr/README.md).
7. **No secrets** in code, logs, fixtures, error messages or documentation.

## Code rules

- **Hexagonal architecture.** `internal/core` holds the domain and use cases and imports only the
  standard library and itself. Adapters (`internal/adapters/...`) and the CLI depend on the core,
  never the other way round. The `depguard` linter enforces this.
- `context.Context` is the first parameter of anything that does I/O.
- No package-level mutable state, no `init()` side effects, no panics outside `main`.
- Wrap errors with `%w`; compare with `errors.Is` / `errors.As`.
- Keep functions short and single-purpose (cyclomatic complexity ≤ 15).
- Go first: other languages only where a platform requires them
  ([ADR-0001](docs/adr/0001-go-first.md)).

## Commits

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/):

```
<type>(<optional scope>): <description>
```

Types: `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`.
The `commit-msg` hook checks this. Keep each commit to one concern.

## Releases

Versions follow [Semantic Versioning](https://semver.org/). To release, move the `[Unreleased]`
entries to a new `## [x.y.z] - YYYY-MM-DD` section, update the compare links at the bottom of the
changelog, and push the tag `vx.y.z`. The release workflow builds the artifacts with GoReleaser and
uses that changelog section as the release notes. The steps are in
[Publishing a release](docs/deploy/README.md#publishing-a-release-owner); run
`make release-check VERSION=x.y.z` before you push the tag.
