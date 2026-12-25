// What must hold for videos that are not for everybody, or that archive.org has already.
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import {
  accessible,
  add,
  button,
  expect,
  link,
  notice,
  picture,
  ready,
  test,
  watchLink
} from './fixtures.js';

const title = 'A walk by the river';
const upload = (/** @type {string} */ line) => line.startsWith('PUT ');
const secret = 'EXAMPLE-cookie-value';

/** What a browser that is logged in to the site exports. @param {import('./world.js').World} world */
function exportCookies(world) {
  const cookies = ['LOGIN_INFO', 'SAPISID']
    .map((name) => ['.youtube.com', 'TRUE', '/', 'TRUE', '1893456000', name, secret].join('\t'))
    .join('\n');
  writeFileSync(join(world.home, 'cookies.txt'), `# Netscape HTTP Cookie File\n${cookies}\n`, {
    mode: 0o600
  });
}

test('a video behind a login waits, and the command of the page lets it start', async ({ page, world }) => {
  const locked = 'Sign in to confirm your age. This video may be inappropriate for some users.';
  world.publish('EXAMPLE0001', { title, locked });
  await ready(page, world);
  await page.goto(`${world.address}/add`);
  await page.getByLabel('Links').fill(watchLink('EXAMPLE0001'));
  await button(page, 'Show preview').click();
  await expect(page.getByText(/^This video is age-restricted. The job waits until/)).toBeVisible();
  await picture(page, 'add-needs-login');
  await accessible(page);
  await page.getByRole('radio', { name: 'Test collection' }).check();
  await button(page, 'Archive one video').click();
  await expect(notice(page, 'One job was added to the queue.')).toBeVisible();
  await page.locator('main ul.panel a').first().click();
  await expect(page.locator('main').getByText('Waiting for a login')).toBeVisible();
  const command = await page.locator('main code', { hasText: 'sessions add' }).textContent();
  await picture(page, 'job-needs-login');
  await accessible(page);
  await link(page, 'Overview').first().click();
  await expect(notice(page, 'One job waits for a login')).toBeVisible();
  await expect(page.getByText(/have stopped and need you|has stopped and needs you/)).toHaveCount(0);
  await page.goBack();

  exportCookies(world);
  const { code, text } = await world.type(command ?? '');
  expect(code, text).toBe(0);
  // Nobody has to press anything: the job starts because of the login.
  await expect(link(page, 'Open on archive.org')).toBeVisible();
  expect(world.printed + text).not.toContain(secret);
  expect(JSON.stringify([...world.outside.items.values()])).not.toContain(secret);
});

for (const availability of ['subscriber_only', 'premium_only', 'private']) {
  test(`a video that is ${availability} is not published`, async ({ page, world }) => {
    world.publish('EXAMPLE0001', { title, availability });
    await ready(page, world);
    await page.goto(`${world.address}/add`);
    await page.getByLabel('Links').fill(watchLink('EXAMPLE0001'));
    await button(page, 'Show preview').click();
    await expect(page.getByText(/^This video is not for everybody .* It is skipped/)).toBeVisible();
    await page.getByRole('radio', { name: 'Test collection' }).check();
    await button(page, 'Archive one video').click();
    await expect(notice(page, 'One job was added to the queue.')).toBeVisible();
    await page.locator('main ul.panel a').first().click();
    await expect(page.locator('main code', { hasText: '--members-only keep-private' })).toBeVisible();
    await expect(page.locator('main').getByText('Skipped', { exact: true })).toBeVisible();
    await picture(page, `job-${availability}`);
    expect(world.outside.log.filter(upload)).toEqual([]);
    expect(world.outside.items.size).toBe(0);
  });
}

test('a members-only video that is kept stays on the server', async ({ page, world }) => {
  const locked = 'Join this channel to get access to members-only content like this video.';
  world.publish('EXAMPLE0001', { title, availability: 'subscriber_only', locked });
  await ready(page, world);
  exportCookies(world);
  for (const command of [
    'yt2aorg sessions add cookies.txt --site youtube.com --member',
    'yt2aorg channels set all --members-only keep-private'
  ]) {
    const { code, text } = await world.type(command);
    expect(code, text).toBe(0);
  }
  await page.goto(`${world.address}/add`);
  await page.getByLabel('Links').fill(watchLink('EXAMPLE0001'));
  await button(page, 'Show preview').click();
  await expect(page.getByText(/saved in the private folder of the server and not published/)).toBeVisible();
  await page.getByRole('radio', { name: 'Test collection' }).check();
  await button(page, 'Archive one video').click();
  await page.locator('main ul.panel a').first().click();
  await expect(notice(page, 'so it is saved in the private folder of the server')).toBeVisible();
  await expect(page.locator('main code')).toHaveText(/ private publish youtube-EXAMPLE0001$/);
  await picture(page, 'job-kept-private');
  await accessible(page);
  expect(world.outside.log.filter(upload)).toEqual([]);
  expect(world.outside.items.size).toBe(0);
});

test('a video that archive.org has is not downloaded', async ({ page, world }) => {
  // The site would refuse every question about it.
  world.publish('EXAMPLE0001', { title, fail: 'Video unavailable' });
  world.outside.addEmptyItem('youtube-EXAMPLE0001', watchLink('EXAMPLE0001'));
  const item = world.outside.items.get('youtube-EXAMPLE0001');
  item?.files.push({ name: 'EXAMPLE0001.mp4', size: 300_000, md5: 'd'.repeat(32) });
  world.publish('EXAMPLE0002', { title: 'Evening concert' });
  await ready(page, world);
  await page.goto(`${world.address}/add`);
  await page.getByLabel('Links').fill(watchLink('EXAMPLE0001'));
  await button(page, 'Show preview').click();
  await expect(notice(page, 'This video is already on archive.org')).toBeVisible();
  await picture(page, 'add-archived');
  await accessible(page);
  await add(page, world, [watchLink('EXAMPLE0001'), watchLink('EXAMPLE0002')]);
  await expect(page.getByText('One video was skipped because it is already on archive.org.')).toBeVisible();
  await link(page, 'Evening concert').click();
  await expect(link(page, 'Open on archive.org')).toBeVisible();
});
