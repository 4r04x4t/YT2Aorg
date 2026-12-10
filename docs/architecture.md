# Architecture

YT2Aorg is one Go module built as a single static binary. This page describes the structure the
code grows into; the [plan](../PLAN.md) lists what exists when.

## Layout

```
cmd/yt2aorg/            main: wiring only
internal/
  buildinfo/            version metadata stamped in at build time
  cli/                  cobra commands; thin, no business logic
  core/                 domain, ports, pure logic, use cases (standard library only)
  adapters/             implementations of the ports: yt-dlp, Internet Archive, storage,
                        Telegram, web, workers
  config/               configuration loading and validation
web/                    dashboard and Telegram Mini App front-end (HTML, CSS, JavaScript)
deploy/                 install scripts, jail and container definitions, cloud setups
```

Today only `cmd/yt2aorg`, `internal/buildinfo` and `internal/cli` exist.

## Dependency rule

```
cli ─┐
     ├──▶ core ◀── adapters
main ┘
```

`internal/core` defines the ports (interfaces) it needs and never imports adapters, the CLI or
third-party packages. Adapters implement the ports. `main` wires adapters into use cases. The
`depguard` linter fails the build when the core imports anything but the standard library and
itself.

## Job lifecycle

```
queued → leased → downloading → uploading → verifying → done
                └──────────────┴────────────┴──────────▶ failed (retried with backoff)
                                                          skipped (already archived)
                                                          cancelled
```

Each video is one job. A worker holds at most one video on disk: it downloads, uploads, verifies
and deletes before taking the next job.

## Deployment tracks

- **Self-hosted:** `yt2aorg serve` runs the bot, dashboard, scheduler and workers on any 24/7
  computer or VPS.
- **Serverless:** a control plane on Telegram Serverless (or the same Go server on a scale-to-zero
  container) starts one cloud job per video.

Both tracks share the same core and worker code. See [ADR-0002](adr/0002-hexagonal-two-tracks.md).
