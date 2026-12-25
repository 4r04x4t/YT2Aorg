# The web interface of YT2Aorg

Svelte 5 in plain JavaScript with JSDoc types. The build goes into `internal/adapters/web/dist`, is
committed, and becomes part of the Go program. Nothing here runs on the server.

| Command                                 | What it does                                                                         |
| --------------------------------------- | ------------------------------------------------------------------------------------ |
| `make web` (in the root)                | Installs the pinned packages and builds; commit the result                           |
| `make web-check` (in the root)          | Everything CI checks                                                                 |
| `npm run dev`                           | Development server with the fake API, then open `http://127.0.0.1:5173/login#t=good` |
| `npm run build && npm run preview:fake` | The built page with the fake API and the real security headers                       |
| `npm test`, `npm run e2e`               | Unit tests, tests in a browser                                                       |
| `npm run e2e:server`                    | Tests in a browser with the real program, see below                                  |
| `node scripts/screenshots.js <folder>`  | A picture of every screen                                                            |

The fake server (`fake/`) needs no internet and no Go. `FAKE=<scenario> npm run dev` chooses what it shows:
`fresh`, `empty`, `busy`, `held`, `attention`, `large`, `user`, `offline`, `polling`, `slow`, `errors`,
`lost`, `lost_part`; `fake/scenarios.js` describes them. While it runs, `POST /__fake/scenario {"name": "held"}` changes it.

The tests in a browser need the Chromium of Playwright once: `npx playwright install chromium`. Without it
they are skipped and say so; in CI, or with `YT2AORG_WEB_REQUIRED=1`, they fail instead.

## Tests with the real program

`npm run e2e:server` builds yt2aorg from this source tree, with the page in `dist`, and uses it in a browser:
first start without anything, keys, links, progress, blocked jobs, channels, restart, logout, HTTPS. It needs
Linux and Go. `YT2AORG_WEB_BINARY=/path/to/yt2aorg` tests another program, and
`YT2AORG_WEB_PICTURES=/some/folder` keeps pictures of the pages.

| File in `tests/server` | Contents                                                                                    |
| ---------------------- | ------------------------------------------------------------------------------------------- |
| `world.js`             | A computer for one test: its own home folder, the program, tools that only look real        |
| `outside.js`           | archive.org and the feed of a channel, behind a proxy that refuses every other address      |
| `ytdlp.js`             | A yt-dlp that knows only the videos of the test                                             |
| `fixtures.js`          | A page that fails the test for every line in the console, foreign request or policy problem |

The program needs no hook for this: it finds the copies through `HTTPS_PROXY` and `SSL_CERT_FILE`. A test fails
when the program wants to reach any other address.

## Rules worth knowing before a change

- Every text is in `internal/core/i18n/locales/*.web.json`, in English and Hungarian. A test fails for a
  missing, unknown or unused key.
- The requests and answers in `internal/adapters/web/testdata/contract` are shared with the Go side. The fake
  server has to return exactly these answers.
- No inline script or style, no request to another place, no `{@html}`: the policy of the server forbids it, and
  every browser test fails when it is broken.
- Text from video sites stands alone in an element with `dir="auto"`.
- Every language is a file of its own, and a browser loads only the one of its reader (`src/lib/i18n.js`).
- Only Svelte ends up in the page. What a browser loads is limited to 90 kB of JavaScript, with the texts of one
  language, and 12 kB of CSS after gzip.
