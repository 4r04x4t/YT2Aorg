# ADR-0006: Pluggable workers, job store and hosting providers

- Status: Accepted; [ADR-0020](0020-google-colab.md) proposes to replace the sentence about Google Colab
- Date: 2026-12-10
- Plan decisions: D12, D13, D19, D29

## Context

Research on 2026-12-10 (see `docs/research/`) compared 25 serverless offerings. The cost driver is
outgoing traffic: every downloaded byte is uploaded again.

## Decision

- One `Worker` port with adapters: local (in-process), attached remote worker (`worker --poll`),
  Scaleway Serverless Jobs, Azure Container Apps Jobs.
- Scaleway is the default serverless worker (free tier, CPU and memory billing only, 24 h runs,
  10 GB disk); Azure is the second (free compute grant, first 100 GB egress per month free).
- Job store: SQLite (`modernc.org/sqlite`) when self-hosted; the Telegram Serverless database or
  Turso when serverless.
- GitHub Actions is used for CI only; its terms rule out using runners as workers.
- Google Colab is supported through an official notebook as a temporary helper (one-off archiving
  or a session-long worker); secrets come from Colab Secrets, never from notebook cells.
- The Telegram Serverless CLI is always the project-local `@tgcloud/cli`; the unscoped npm
  package `tgcloud` is unrelated third-party code.

## Consequences

- Free tiers can change without forcing a redesign.
- Each provider adapter needs its own setup script and documentation page.
