import { accessible, expect, picture, ready, test, watchLink } from './fixtures.js';

const channel = 'UCExample0Channel0000000';
const sizes = { desktop: { width: 1280, height: 900 }, phone: { width: 390, height: 844 } };
const missing = '0'.repeat(32);

/** A server with an archived, a blocked, a running and a waiting job, and a channel. */
async function busy(page, world) {
  world.publish('EXAMPLE0001', { title: 'A walk by the river' });
  world.publish('EXAMPLE0002', { title: 'Night train' });
  world.publish('EXAMPLE0003', { title: 'رحلة إلى الميناء القديم عند الفجر', bytes: 90_000_000 });
  world.publish('EXAMPLE0004', { title: 'Árvíztűrő <b>tükörfúrógép</b> 🎞️ '.repeat(6) });
  world.outside.addEmptyItem('youtube-EXAMPLE0002', watchLink('EXAMPLE0002'));
  world.openChannel(channel, '@example', ['EXAMPLE0001']);
  world.holdDownload('EXAMPLE0003');
  await ready(page, world);
  await yt2aorg(world, 'channels', 'add', 'https://www.youtube.com/@example');
  const jobs = {};
  for (const [id, state] of [
    ['EXAMPLE0001', 'done'],
    ['EXAMPLE0002', 'blocked'],
    ['EXAMPLE0003', 'downloading'],
    ['EXAMPLE0004', 'queued']
  ]) {
    await yt2aorg(world, 'jobs', 'add', watchLink(id));
    await expect(async () => {
      const job = await jobOf(page, watchLink(id));
      expect(job?.state).toBe(state);
      jobs[id] = job.id;
    }).toPass();
  }
  await expect
    .poll(async () => (await ask(page, `/jobs/${jobs.EXAMPLE0003}`)).progress?.done_bytes)
    .toBeGreaterThan(0);
  return jobs;
}

async function yt2aorg(world, ...args) {
  const { code, text } = await world.command(...args, '--collection', 'test_collection');
  expect(code, text).toBe(0);
}

/** The job of a link, in whatever list it is by now. */
async function jobOf(page, address) {
  for (const view of ['queue', 'attention', 'history']) {
    const { jobs } = await ask(page, `/jobs?view=${view}&q=${encodeURIComponent(address)}`);
    if (jobs[0]) return jobs[0];
  }
  return undefined;
}

/** Asks the server with the login of the page. */
const ask = (page, path) => page.evaluate(async (address) => (await fetch(address)).json(), `/api/v1${path}`);

test.describe('every page', () => {
  test.use({ provoked: /^\/api\/v1\/(jobs|channels)\/\w+ 404$/ });

  for (const [language, name] of [
    ['en', 'English'],
    ['hu', 'Magyar']
  ]) {
    test(`works with real data, light and dark, wide and narrow (${language})`, async ({ page, world }) => {
      test.setTimeout(400_000);
      const jobs = await busy(page, world);
      const pages = {
        overview: '/',
        add: '/add',
        jobs: '/jobs',
        'jobs-attention': '/jobs?view=attention',
        'jobs-history': '/jobs?view=history',
        'job-archived': `/jobs/${jobs.EXAMPLE0001}`,
        'job-blocked': `/jobs/${jobs.EXAMPLE0002}`,
        'job-running': `/jobs/${jobs.EXAMPLE0003}`,
        'job-long-title': `/jobs/${jobs.EXAMPLE0004}`,
        'job-missing': `/jobs/${missing}`,
        channels: '/channels',
        channel: `/channels/${channel}`,
        'channel-new': '/channels/new',
        settings: '/settings',
        keys: '/settings/archive-keys',
        setup: '/setup',
        missing: '/nothing-here'
      };
      await page.goto(`${world.address}/settings`);
      await page.getByRole('radio', { name }).check();
      await expect(page.locator('html')).toHaveAttribute('lang', language);
      for (const [title, path] of Object.entries(pages)) {
        await test.step(title, async () => {
          await page.goto(world.address + path);
          await expect(page.locator('h1')).toBeVisible();
          await expect(page.locator('[aria-busy=true]')).toHaveCount(0);
          for (const [size, viewport] of Object.entries(sizes)) {
            await page.setViewportSize(viewport);
            for (const colorScheme of /** @type {const} */ (['light', 'dark'])) {
              await page.emulateMedia({ colorScheme });
              await accessible(page);
              await picture(page, `page-${title}.${size}.${colorScheme}.${language}`);
            }
            const over = await page.evaluate(
              () => document.documentElement.scrollWidth - document.documentElement.clientWidth
            );
            expect(over, 'nothing is wider than the window').toBeLessThanOrEqual(0);
          }
          // No key of a text, no word of the program and no empty value may show up.
          const text = await page.locator('body').innerText();
          expect(text).not.toMatch(/\bweb\.[a-z_]+\.|undefined|\bNaN\b|\[object|\{[a-z]+\}/);
        });
      }
    });
  }
});
