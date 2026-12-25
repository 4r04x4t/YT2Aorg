import { expect } from '@playwright/test';
import { FakeServer } from '../../fake/server.js';
import { test as base } from '../browser.js';
import { watch } from '../watch.js';

export { expect };

/**
 * @typedef {object} App
 * @property {FakeServer} server
 * @property {string} address
 * @property {(path: string) => Promise<void>} go opens a page with the session of the test
 * @property {(times?: number) => void} tick lets time pass on the server
 */

/** A browser writes a line for every answer above 399; all others are mistakes of the page. */
const harmless = /^Failed to load resource/;

/** Tests get a page that watches itself, see watch.js. */
export const test = base.extend({
  scenario: ['busy', { option: true }],
  language: ['en', { option: true }],
  /** Ticks per second; 0 lets the test move the time by itself. */
  speed: [0, { option: true }],
  /** What a test provokes on purpose. */
  provoked: [/^$/, { option: true }],

  server: async ({ scenario, speed, language }, use) => {
    const server = new FakeServer({ scenario, speed: speed || 1e-6 });
    server.api.language = language;
    server.address = await server.listen();
    await use(server);
    await server.close();
  },

  page: async ({ page, server, provoked }, use) => {
    const watched = await watch(page, {
      addresses: () => [server.address],
      harmless: (text) => [harmless, provoked].some((known) => known.test(text))
    });
    await use(page);
    expect(await watched.finish()).toEqual([]);
  },

  app: async ({ page, server }, use) => {
    await page.goto(`${server.address}/login#t=good`);
    await page.waitForURL((url) => url.pathname !== '/login');
    await use({
      server,
      address: server.address,
      async go(path) {
        await page.goto(server.address + path);
        await expect(page.locator('h1')).toBeVisible();
      },
      tick(times = 1) {
        for (let i = 0; i < times; i++) server.tick();
      }
    });
  }
});

export const heading = (page) => page.getByRole('heading', { level: 1 });
export const button = (page, name) => page.getByRole('button', { name, exact: true });
export const link = (page, name) => page.getByRole('link', { name });
export const notice = (page, text) => page.locator('.notice', { hasText: text });

/** @param {FakeServer} server */
export const jobWith = (server, key) => server.api.jobs.find((job) => job.problem?.key === key);
