# ADR-0001: Go first; other languages only where a platform requires them

- Status: Accepted
- Date: 2026-12-10
- Plan decisions: D1, D2

## Context

The project owner requires Go and clean code from the first commit. Two parts cannot be Go:
browser front-ends (HTML/CSS/JavaScript) and Telegram Serverless, which only runs JavaScript.

## Decision

- All logic is Go 1.27+, built with `CGO_ENABLED=0` for Linux, macOS, Windows and FreeBSD on
  amd64 and arm64.
- The web dashboard front-end is HTML, CSS and JavaScript by design ([ADR-0005](0005-interfaces.md)).
- On Telegram Serverless, prefer Go compiled to WebAssembly; if the platform does not allow it,
  use a thin JavaScript adapter that only routes updates and calls the database; if the platform
  is too limited, run the Go server as the control plane instead.

## Consequences

- One static binary runs everywhere; contributors need one main toolchain.
- JavaScript code is held to the same rules (linting, type checks, tests) but stays free of
  business logic.
