// Keeps the page small: limits after gzip, as in section 11.1 of the specification. They are about what a
// browser loads, so only the largest one of the languages counts.
import { readdirSync, readFileSync } from 'node:fs';
import { gzipSync } from 'node:zlib';

const limits = { js: 90_000, css: 12_000 };
const folder = new URL('../../internal/adapters/web/dist/assets/', import.meta.url);
/** @type {Record<string, number>} */
const sums = {};
let language = 0;
for (const name of readdirSync(folder)) {
  const kind = name.split('.').at(-1) ?? '';
  const size = gzipSync(readFileSync(new URL(name, folder)), { level: 9 }).length;
  if (/^[\w-]+\.web-[\w-]+\.js$/.test(name)) language = Math.max(language, size);
  else sums[kind] = (sums[kind] ?? 0) + size;
}
sums.js = (sums.js ?? 0) + language;
process.stdout.write(`${language} bytes of it for the texts\n`);
for (const [kind, limit] of Object.entries(limits)) {
  const size = sums[kind] ?? 0;
  process.stdout.write(`${kind}: ${size} of ${limit} bytes after gzip\n`);
  if (size > limit) process.exitCode = 1;
}
