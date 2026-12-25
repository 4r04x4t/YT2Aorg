// The contract examples are the raw material of the fake server, so names and types cannot drift apart.
import { readFileSync } from 'node:fs';

const folder = new URL('../../internal/adapters/web/testdata/', import.meta.url);

/** @param {string} name for example jobs.queue.json */
export function example(name) {
  return JSON.parse(readFileSync(new URL(`contract/${name}`, folder), 'utf8'));
}

/** @param {string} name */
export function exampleBody(name) {
  return example(name).response.body;
}

export function exampleStream() {
  return readFileSync(new URL('contract/events.sse', folder), 'utf8');
}

/** The headers of section 6.3 of the specification, as the real server sends them. */
export function readHeaders() {
  return JSON.parse(readFileSync(new URL('headers.json', folder), 'utf8'));
}

export function readTexts() {
  const file = new URL('../../internal/core/i18n/locales/en.web.json', import.meta.url);
  return JSON.parse(readFileSync(file, 'utf8'));
}
