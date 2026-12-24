# ADR-0002: Hexagonal architecture and two deployment tracks on one core

- Status: Accepted
- Date: 2026-12-10
- Plan decisions: D3

## Context

The same archiving logic must run from a CLI, a self-hosted server and serverless jobs, and must be
testable without network access.

## Decision

- Ports and adapters: `internal/core` (domain, ports, use cases) imports only the standard library
  and itself; `internal/adapters/*` implement the ports; `internal/cli` and `cmd/` wire them.
  `depguard` enforces the rule.
- Two tracks share the core: **self-hosted** (`yt2aorg serve`) and **serverless** (control plane
  plus one cloud job per video). They are developed in parallel after the CLI MVP.

## Consequences

- Use cases are unit-tested with in-memory fakes.
- A new provider, store or interface is a new adapter, not a rewrite.
- More packages and interfaces than a single-package tool would need.
