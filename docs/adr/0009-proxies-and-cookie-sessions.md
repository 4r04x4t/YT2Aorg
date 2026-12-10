# ADR-0009: Proxy pool and cookie sessions

- Status: Accepted
- Date: 2026-12-10
- Plan decisions: D24, D25

## Context

Video sites block datacenter IPs, rate-limit single addresses, geo-restrict videos and require a
logged-in session for some content.

## Decision

- A pool of HTTP, HTTPS and SOCKS5 proxies with labels, health checks and cool-down. Strategies:
  round-robin, sticky per job, failover on bot-check, HTTP 429 or timeout. Assignable per site or
  channel.
- Cookie sessions: users supply their own `cookies.txt` (bot, dashboard, CLI) or, self-hosted,
  `--cookies-from-browser`. Several named sessions per site, each optionally pinned to one proxy,
  with validity checks, expiry alerts and rotation. Sessions belong to one user and are never
  shared.

## Consequences

- One blocked address or expired session does not stop the queue.
- Proxy and session stores hold sensitive data and follow ADR-0008.
