import { AxeBuilder } from '@axe-core/playwright';
import { expect } from '@playwright/test';
import { mkdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { test as base } from '../browser.js';
import { watch } from '../watch.js';
import { World } from './world.js';

export { expect };

/** What the global setup made: the program and the certificate of the test's archive.org. */
function given() {
  const folder = process.env.YT2AORG_WEB_FOLDER ?? '';
  const [file, keyFile] = [join(folder, 'cert.pem'), join(folder, 'key.pem')];
  const tls = { cert: readFileSync(file, 'utf8'), key: readFileSync(keyFile, 'utf8'), file, keyFile };
  return { program: process.env.YT2AORG_WEB_BINARY ?? '', tls };
}

/**
 * Every test gets a computer of its own with the real program, and a page that watches itself. A test names
 * in `provoked` the lines that the browser may write, such as the refusal of a login; every other line fails.
 */
export const test = base.extend({
  /** @type {any} "GET /api/v1/session 401" and the like */
  provoked: [/^$/, { option: true }],

  world: async ({}, use, testInfo) => {
    const world = new World(given());
    await world.open();
    let problem;
    try {
      await use(world);
    } finally {
      await testInfo.attach('server.log', { body: world.printed, contentType: 'text/plain' });
      problem = await world.close().catch((error) => error);
    }
    if (problem) throw problem;
    expect(world.outside.refused, 'the program asked for these addresses').toEqual([]);
  },

  page: async ({ page, world, provoked }, use) => {
    const watched = await watch(page, {
      addresses: () => [world.address, ...world.addresses],
      harmless: (text, url) => {
        const failed = /^Failed to load resource: .*?(?:status of (\d+)|(net::\w+))/.exec(text);
        if (!failed) return provoked.test(text);
        return provoked.test(`${url.replace(world.address, '')} ${failed[1] ?? failed[2]}`);
      }
    });
    await use(page);
    expect(await watched.finish()).toEqual([]);
  }
});

/** Opens the link that the command prints. */
export async function login(page, world) {
  await page.goto(await world.loginLink());
  await page.waitForURL((url) => url.pathname !== '/login');
  await expect(heading(page)).toBeVisible();
}

/** A server that is set up completely, and a page that is logged in. */
export async function ready(page, world) {
  world.install('yt-dlp', 'deno', 'ffmpeg');
  world.saveKeys();
  await world.start();
  await login(page, world);
}

/** Adds links on the page and returns when they are in the queue. */
export async function add(page, world, links, { collection = 'Test collection' } = {}) {
  await page.goto(`${world.address}/add`);
  await page.getByLabel('Links').fill(links.join('\n'));
  await button(page, 'Show preview').click();
  await page.getByRole('radio', { name: collection }).check();
  await page.getByRole('button', { name: /^Archive (one|\d+) videos?$/ }).click();
  await expect(page.getByText(/added to the queue\.$/)).toBeVisible();
}

export const watchLink = (id) => `https://www.youtube.com/watch?v=${id}`;
export const heading = (page) => page.getByRole('heading', { level: 1 });
export const button = (page, name) => page.getByRole('button', { name, exact: true });
export const link = (page, name) => page.getByRole('link', { name });
export const notice = (page, text) => page.locator('.notice', { hasText: text });

/** Fails for everything that axe finds. */
export async function accessible(page) {
  const { violations } = await new AxeBuilder({ page }).analyze();
  expect(violations.map(({ id, nodes }) => `${id}: ${nodes.map(({ html }) => html).join(' ')}`)).toEqual([]);
}

/** Takes a picture when YT2AORG_WEB_PICTURES names a folder. */
export async function picture(page, name) {
  const folder = process.env.YT2AORG_WEB_PICTURES;
  if (!folder) return;
  mkdirSync(folder, { recursive: true });
  const size = page.viewportSize();
  // The menu of a phone stays at the bottom of the window, so the window becomes as high as the page.
  const height = await page.evaluate(() => document.documentElement.scrollHeight);
  if (size && height > size.height) await page.setViewportSize({ ...size, height });
  await page.screenshot({ path: join(folder, `${name}.png`) });
  if (size) await page.setViewportSize(size);
}
