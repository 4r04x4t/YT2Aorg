# ADR-0005: Telegram bot, web dashboard, auth and languages

- Status: Accepted; changed by [ADR-0015](0015-web-interface.md) (login without Telegram)
- Date: 2026-12-10
- Plan decisions: D9, D10, D11, D14

## Context

Users drive the archiver from Telegram, a browser or a terminal, in more than one language.

## Decision

- Go Telegram bot (`github.com/go-telegram/bot`): long polling on a 24/7 machine, webhook with a
  secret token when exposed.
- One web front-end in HTML and JavaScript (`web/`, Vite + Svelte, JSDoc types) serves as both the
  browser dashboard (embedded in the Go binary, JSON + SSE API) and the Telegram Mini App.
- Auth: an allowlist of Telegram user IDs with roles; browser login by one-time link from the bot;
  Mini App via Telegram's signed `initData`; CSRF protection and secure cookies.
- i18n from the start: every user-facing string comes from a message catalog; English and
  Hungarian ship; CI fails on missing keys.

## Consequences

- Bot, dashboard and Mini App have the same features because they call the same use cases.
- Adding a language is adding one catalog file.
