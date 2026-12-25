// Takes a picture of every screen: node scripts/screenshots.js <folder> [part of a name]
// Needs a build. Phone and desktop, light and dark, both languages; the data comes from the fake server.
import { chromium } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { join } from 'node:path';
import { jobId } from '../fake/data.js';
import { FakeServer } from '../fake/server.js';

const [folder = 'screenshots', wanted = ''] = process.argv.slice(2);
const sizes = { phone: { width: 390, height: 844 }, desktop: { width: 1280, height: 900 } };
const links = [
  'https://www.youtube.com/watch?v=EXAMPLE0009',
  'https://www.youtube.com/watch?v=EXAMPLE0010',
  'https://www.youtube.com/watch?v=EXAMPLE0011'
].join('\n');

const submit = (page) => page.locator('form button[type=submit]').first().click();
const preview = async (page, server, text = links) => {
  await page.locator('textarea').fill(text);
  await submit(page);
  for (let i = 0; i < 12; i++) server.tick();
};
const fillKeys = async (page, access, secret) => {
  await page.locator('input[name=access_key]').fill(access);
  await page.locator('input[name=secret_key]').fill(secret);
};
const problem = (key) => (server) => `/jobs/${server.api.jobs.find((job) => job.problem?.key === key)?.id}`;

/** name: [scenario, address, what happens there]. No address: without a login. */
const screens = {
  login: ['busy', null],
  'login-refused': ['busy', null, async (page, server) => page.goto(`${server.address}/login#t=used`)],
  'login-failed': [
    'busy',
    null,
    async (page, server) => {
      const failure = { status: 500, json: { error: { code: 'internal' } } };
      await page.route('**/api/v1/login', (route) => route.fulfill(failure));
      await page.goto(`${server.address}/login#t=${'a'.repeat(43)}`);
    }
  ],
  setup: ['fresh', '/setup'],
  'setup-lost': ['lost_part', '/setup'],
  'setup-ready': ['busy', '/setup'],
  'keys-missing': ['fresh', '/settings/archive-keys'],
  'keys-errors': [
    'fresh',
    '/settings/archive-keys',
    async (page) => {
      await fillKeys(page, 'two words', '');
      await submit(page);
    }
  ],
  'keys-rejected': [
    'fresh',
    '/settings/archive-keys',
    async (page) => {
      await fillKeys(page, 'REJECTED0000', 'EXAMPLEsecret001');
      await submit(page);
    }
  ],
  'keys-saved': [
    'fresh',
    '/settings/archive-keys',
    async (page) => {
      await fillKeys(page, 'EXAMPLEaccess001', 'EXAMPLEsecret001');
      await submit(page);
    }
  ],
  'overview-setup': ['fresh', '/'],
  'overview-empty': ['empty', '/'],
  'overview-busy': ['busy', '/'],
  'overview-held': ['held', '/'],
  'overview-attention': ['attention', '/'],
  'overview-lost': ['lost_part', '/'],
  'overview-user': ['user', '/'],
  'overview-offline': ['busy', '/', async (_page, server) => server.setDown(true)],
  add: ['busy', '/add'],
  'add-lost': ['lost_part', '/add'],
  'add-checking': [
    'busy',
    '/add',
    async (page) => {
      await page.locator('textarea').fill(links);
      await submit(page);
    }
  ],
  'add-preview': ['busy', '/add', preview],
  'add-refused': [
    'busy',
    '/add',
    (page, server) => preview(page, server, 'no link\nhttps://www.youtube.com/watch?v=robot')
  ],
  'add-no-collection': [
    'busy',
    '/add',
    async (page, server) => {
      await preview(page, server);
      await page.locator('input[name=collection]').first().waitFor();
      await submit(page);
    }
  ],
  'add-result': [
    'busy',
    '/add',
    async (page, server) => {
      await preview(page, server, `${links}\nhttps://www.youtube.com/watch?v=EXAMPLE0005`);
      await page.locator('input[name=collection][value=test]').check();
      await submit(page);
    }
  ],
  'add-notes': [
    'busy',
    '/add',
    async (page, server) => {
      const youtube = ['login', 'halfway', 'stored', '@toomany-some'].map(
        (id) => `https://www.youtube.com/${id}`
      );
      await preview(page, server, ['https://www.twitch.tv/videos/1000004', ...youtube].join('\n'));
      await page.locator('input[name=collection][value=test]').check();
    }
  ],
  'add-one': ['busy', '/add', (page, server) => preview(page, server, 'https://www.youtube.com/watch?v=one')],
  'add-archived': [
    'busy',
    '/add',
    (page, server) => preview(page, server, 'https://www.youtube.com/watch?v=stored')
  ],
  'jobs-queue': ['busy', '/jobs'],
  'jobs-attention': ['attention', '/jobs?view=attention'],
  'jobs-history': ['busy', '/jobs?view=history'],
  'jobs-odd-titles': ['large', '/jobs'],
  'jobs-empty': ['empty', '/jobs'],
  'jobs-search': ['busy', '/jobs?q=nothing'],
  'job-downloading': ['busy', `/jobs/${jobId(0)}`],
  'job-recording': ['busy', `/jobs/${jobId(2)}`],
  'job-waiting': ['busy', `/jobs/${jobId(10)}`],
  'job-blocked': ['attention', problem('unproven_item')],
  'job-login': ['attention', problem('session_age')],
  'job-kept': ['attention', problem('kept_private')],
  'job-gap': ['attention', problem('recording_incomplete')],
  'job-extras-gap': ['attention', problem('extras_incomplete')],
  'job-extras-chat': ['busy', `/jobs/${jobId(11)}`],
  'job-paused': ['attention', `/jobs/${jobId(60)}`],
  'job-again': ['attention', `/jobs/${jobId(63)}`],
  'job-on-hold': ['held', `/jobs/${jobId(5)}`],
  'job-done': ['busy', `/jobs/${jobId(6)}`],
  'job-skipped': ['busy', `/jobs/${jobId(7)}`],
  'job-cancel': [
    'busy',
    `/jobs/${jobId(0)}`,
    async (page) =>
      page
        .locator('main button', { hasText: /Cancel the job|Feladat megszakítása/ })
        .first()
        .click()
  ],
  'job-missing': ['busy', `/jobs/${'0'.repeat(32)}`],
  channels: ['busy', '/channels'],
  'channels-empty': ['empty', '/channels'],
  'channel-trouble': ['attention', '/channels/UCExample1Channel0000000'],
  'channel-new': ['busy', '/channels/new'],
  'channel-new-errors': [
    'busy',
    '/channels/new',
    async (page) => {
      await page.locator('summary').click();
      await page.locator('input[name=quiet_from]').fill('22:00');
      await submit(page);
    }
  ],
  'channel-new-twitch': [
    'busy',
    '/channels/new',
    async (page) => {
      await page.locator('input[name=url]').fill('https://www.twitch.tv/examplestreamer');
      await page.locator('input[name=collection]').fill('test_collection');
    }
  ],
  channel: ['busy', (server) => `/channels/${server.api.channels[0].id}`],
  settings: ['busy', '/settings', async (page) => page.locator('summary').first().click()],
  missing: ['busy', '/nothing-here']
};

mkdirSync(folder, { recursive: true });
const browser = await chromium.launch();

async function take(name, language, scheme, size) {
  const [scenario, address, act] = screens[name];
  const server = new FakeServer({ scenario, speed: 0.001 });
  server.address = await server.listen();
  server.api.language = language;
  const context = await browser.newContext({
    viewport: sizes[size],
    colorScheme: scheme,
    locale: language === 'hu' ? 'hu-HU' : 'en-GB',
    timezoneId: 'Europe/Budapest',
    reducedMotion: 'reduce',
    deviceScaleFactor: 1
  });
  const page = await context.newPage();
  if (address === null) await page.goto(`${server.address}/login`);
  else {
    await page.goto(`${server.address}/login#t=good`);
    await page.waitForURL((url) => url.pathname !== '/login');
    await page.goto(server.address + (typeof address === 'function' ? address(server) : address));
  }
  await page.waitForLoadState('networkidle').catch(() => {});
  await page.locator('h1').waitFor();
  if (act) await act(page, server);
  await page.waitForTimeout(500);
  // The menu of a phone stays at the bottom of the window, so the window becomes as high as the page.
  const height = await page.evaluate(() => document.documentElement.scrollHeight);
  if (height > sizes[size].height) await page.setViewportSize({ ...sizes[size], height });
  await page.screenshot({ path: join(folder, `${name}.${size}.${scheme}.${language}.png`) });
  await context.close();
  await server.close();
}

const jobs = Object.keys(screens)
  .filter((name) => name.includes(wanted))
  .flatMap((name) =>
    ['en', 'hu'].flatMap((language) =>
      ['light', 'dark'].flatMap((scheme) =>
        Object.keys(sizes).map((size) => () => take(name, language, scheme, size))
      )
    )
  );
let failed = 0;
await Promise.all(
  Array.from({ length: 6 }, async () => {
    for (let job = jobs.shift(); job; job = jobs.shift()) {
      await job().catch((error) => {
        failed += 1;
        process.stderr.write(`${error.message.split('\n')[0]}\n`);
      });
    }
  })
);
await browser.close();
process.exitCode = failed ? 1 : 0;
