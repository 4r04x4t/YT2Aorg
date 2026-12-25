import { rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import {
  accessible,
  add,
  button,
  expect,
  heading,
  link,
  login,
  notice,
  picture,
  ready,
  test,
  watchLink
} from './fixtures.js';

// What happens on a server that has worked before.

const title = 'A walk by the river';
const video = watchLink('EXAMPLE0001');

test('a tool that disappears is missed, and its repair is noticed without a click', async ({
  page,
  world
}) => {
  world.publish('EXAMPLE0001', { title });
  await ready(page, world);
  rmSync(join(world.tools, 'yt-dlp'));
  await page.goto(`${world.address}/setup`);
  await button(page, 'Check now').click();
  await expect(page.getByText('The queue is running, but something it needs is missing now.')).toBeVisible();
  await picture(page, 'trouble-lost-setup');
  await accessible(page);
  await link(page, 'Overview').first().click();
  await expect(notice(page, 'Something the server needs is missing')).toBeVisible();
  await picture(page, 'trouble-lost-overview');
  await link(page, 'Add').first().click();
  await notice(page, 'cannot look up links yet').getByRole('link').click();
  await expect(heading(page)).toHaveText('Tools and disk');
  world.install('yt-dlp');
  await expect(notice(page, 'Everything is ready')).toBeVisible({ timeout: 40_000 });
  await add(page, world, [video]);
});

test('a bot check pauses the site; the page explains it and can go on', async ({ page, world }) => {
  world.publish('EXAMPLE0001', { title });
  await ready(page, world);
  await page.goto(`${world.address}/add`);
  await page.getByLabel('Links').fill(video);
  await button(page, 'Show preview').click();
  await page.getByRole('radio', { name: 'Test collection' }).check();
  const robot = "Sign in to confirm you're not a bot. Use --cookies for the authentication.";
  world.publish('EXAMPLE0001', { title, fail: robot });
  await button(page, 'Archive one video').click();
  await link(page, title).click();
  await expect(
    page.getByText(/The server tries again by itself at .* the site wants to see a login/)
  ).toBeVisible();
  await picture(page, 'trouble-bot-check-job');
  await accessible(page);

  // Nobody asks the site about another link meanwhile. A video can wait, a channel cannot be read.
  const asked = world.runs().length;
  await page.goto(`${world.address}/add`);
  await page.getByLabel('Links').fill('https://www.youtube.com/watch?v=EXAMPLE0002');
  await button(page, 'Show preview').click();
  await expect(notice(page, /youtube\.com asked for a bot check.*start by themselves/)).toBeVisible();
  await picture(page, 'trouble-bot-check-preview');
  await accessible(page);
  await button(page, 'Discard').click();
  await page.getByLabel('Links').fill('https://www.youtube.com/@example');
  await button(page, 'Show preview').click();
  await expect(page.getByText(/^youtube\.com asked for a bot check.*cannot be read now/)).toBeVisible();
  expect(world.runs()).toHaveLength(asked);

  await link(page, 'Overview').first().click();
  const pause = notice(page, 'youtube.com asked for a bot check');
  await expect(pause).toBeVisible();
  await picture(page, 'trouble-bot-check-overview');
  await accessible(page);
  world.publish('EXAMPLE0001', { title });
  await button(pause, 'Try now').click();
  await expect(pause).toHaveCount(0);
  await expect(page.locator('main').getByText('Archived', { exact: true })).toBeVisible({ timeout: 60_000 });
});

test('a cookies file that is not there is a part of the setup', async ({ page, world }) => {
  world.publish('EXAMPLE0001', { title });
  world.install('yt-dlp', 'deno', 'ffmpeg');
  world.saveKeys();
  const cookies = join(world.home, 'cookies.txt');
  // Names with a dot, as the settings page and the guide write them.
  world.configure('data_cap.limit: 100GB\ncookies: ~/cookies.txt');
  await world.start();
  await login(page, world);
  await expect(heading(page)).toHaveText('Finish the setup');
  await expect(page.getByRole('heading', { name: 'Cookies file' })).toBeVisible();
  await expect(page.getByText(cookies)).toBeVisible();
  await picture(page, 'trouble-cookies');
  await accessible(page);
  writeFileSync(cookies, '# Netscape HTTP Cookie File\n', { mode: 0o600 });
  await expect(notice(page, 'Everything is ready')).toBeVisible({ timeout: 40_000 });
  await page.goto(`${world.address}/settings`);
  await page.getByText('Limits and speed').click();
  await expect(page.getByText('100GB', { exact: true })).toBeVisible();
});

test('after a power failure nothing runs that has no worker', async ({ page, world }) => {
  world.publish('EXAMPLE0001', { title });
  await ready(page, world);
  const release = world.holdDownload('EXAMPLE0001');
  await add(page, world, [video]);
  await link(page, title).click();
  await expect(page.getByText('40%')).toBeVisible();
  await page.goto('about:blank');
  await world.kill();
  release();
  rmSync(join(world.tools, 'ffmpeg'));
  await world.start();
  await login(page, world);
  await expect(heading(page)).toHaveText('Finish the setup');
  await link(page, 'Overview').first().click();
  await expect(page.getByText('Nothing is running.')).toBeVisible();
  await expect(page.getByText('0 of 1 in use').first()).toBeVisible();
  await expect(link(page, 'One more job is waiting.')).toBeVisible();
  await link(page, 'One more job is waiting.').click();
  await expect(page.locator('main').getByText('Waiting', { exact: true })).toBeVisible();
  await expect(page.getByText('Downloading')).toHaveCount(0);
});

test('a preview outlives a reload of the page, however often', async ({ page, world }) => {
  world.publish('EXAMPLE0001', { title });
  await ready(page, world);
  await page.goto(`${world.address}/add`);
  await page.getByLabel('Links').fill(video);
  await button(page, 'Show preview').click();
  await expect(page.getByText(title)).toBeVisible();
  for (let i = 0; i < 6; i++) {
    await page.reload();
    await expect(page.getByText(title)).toBeVisible();
  }
  // Tabs that are gone for good do not lock the page either.
  for (let i = 0; i < 6; i++) {
    await page.evaluate(() => sessionStorage.clear());
    await page.reload();
    await page.getByLabel('Links').fill(video);
    await button(page, 'Show preview').click();
    await expect(page.getByText(title)).toBeVisible();
  }
  await page.getByRole('radio', { name: 'Test collection' }).check();
  await button(page, 'Archive one video').click();
  await expect(notice(page, 'One job was added to the queue.')).toBeVisible();
});
