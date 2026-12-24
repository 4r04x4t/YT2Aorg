# ADR-0008: Secrets, license, changelog and releases

- Status: Accepted
- Date: 2026-12-10
- Plan decisions: D15, D18

## Context

The tools this project replaces leaked credentials (passwords in notebooks, keys over plain HTTP)
and had no release discipline.

## Decision

- Secrets come only from the environment, a provider secret store, or a `0600` file. Cookies and
  proxy credentials are stored encrypted (AES-GCM). Secrets never appear in logs, git, plaintext
  database fields or the UI.
- License: GPL-3.0-or-later.
- `CHANGELOG.md` follows Keep a Changelog 1.1.0; versions follow SemVer; commits follow
  Conventional Commits. GoReleaser builds releases and uses the changelog section as release notes.
- CI enforces formatting, linting, tests with the race detector, a 90 % coverage gate, a
  cross-platform release build and a changelog entry for shipped code.

## Consequences

- Every user-visible change is traceable to a changelog entry.
- Contributors must run the hooks or `make check` before pushing.
