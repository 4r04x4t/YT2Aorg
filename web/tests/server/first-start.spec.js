import { readFileSync, statSync } from 'node:fs';
import { goodKeys } from './outside.js';
import {
  accessible,
  button,
  expect,
  heading,
  link,
  login,
  notice,
  picture,
  test,
  watchLink
} from './fixtures.js';

test.use({ provoked: /^\/api\/v1\/settings\/archive-keys 422$/ });

test('from an empty computer to the first archived video', async ({ page, world }) => {
  world.publish('EXAMPLE0001', { title: 'A walk by the river', bytes: 6_000_000 });
  world.publish('EXAMPLE0002', { title: 'Night train' });
  await world.start();
  await expect.poll(() => world.printed).toContain('The server starts, but the queue is paused');
  expect(world.printed).toContain(`Web interface: ${world.address}`);
  expect(world.printed).toMatch(
    new RegExp(`^ {2}ssh .*-L ${world.port}:127.0.0.1:${world.port} SERVER$`, 'm')
  );

  await login(page, world);
  await expect(heading(page)).toHaveText('Finish the setup');
  await expect(page.getByText('1 of 5 required parts are ready')).toBeVisible();
  await expect(page.getByText('setup --skip-keys')).toBeVisible();
  await picture(page, 'first-1-setup');
  await accessible(page);

  await test.step('keys: refused, then accepted, without a restart', async () => {
    await link(page, 'Enter the keys').click();
    const [access, secret] = [page.getByLabel('Access key'), page.getByLabel('Secret key', { exact: true })];
    await expect(page.getByText(`in ${world.keysFile}, a file that only`)).toBeVisible();
    await access.fill('EXAMPLEwrong0001');
    await secret.fill(goodKeys.secret);
    await button(page, 'Check and save').click();
    await expect(notice(page, 'archive.org did not accept these keys')).toBeFocused();
    expect(() => statSync(world.keysFile)).toThrow();
    await picture(page, 'first-2-keys-refused');
    await access.fill(goodKeys.access);
    await secret.fill(goodKeys.secret);
    await button(page, 'Check and save').click();
    await expect(notice(page, 'Saved. archive.org accepts the keys.')).toBeFocused();
    await picture(page, 'first-3-keys-saved');
    expect(readFileSync(world.keysFile, 'utf8')).toContain(goodKeys.secret);
    expect(statSync(world.keysFile).mode & 0o777).toBe(0o600);
  });

  await test.step('the tools appear, and the queue starts by itself', async () => {
    await link(page, 'Finish the setup').click();
    await expect(page.getByText('2 of 5 required parts are ready')).toBeVisible();
    world.install('yt-dlp', 'deno', 'ffmpeg');
    await button(page, 'Check now').click();
    await expect(notice(page, 'Everything is ready')).toBeVisible();
    await picture(page, 'first-4-ready');
  });

  await test.step('links: two accepted, two refused', async () => {
    await link(page, 'Add videos').click();
    const links = [watchLink('EXAMPLE0001'), 'no link', watchLink('EXAMPLE0002'), watchLink('EXAMPLE0009')];
    await page.getByLabel('Links').fill(links.join('\n'));
    await button(page, 'Show preview').click();
    await expect(page.getByText('A walk by the river')).toBeVisible();
    await expect(page.getByText('2 links were not accepted')).toBeVisible();
    await picture(page, 'first-5-preview');
    await accessible(page);
    const archive = button(page, 'Archive 2 videos');
    await archive.click();
    await expect(page.getByText('Several videos need a collection.')).toBeVisible();
    await page.getByRole('radio', { name: 'Test collection' }).check();
    world.outside.hold();
    const release = world.holdDownload('EXAMPLE0001');
    await archive.click();
    await expect(notice(page, '2 jobs were added to the queue.')).toBeVisible();
    await picture(page, 'first-6-queued');

    await link(page, 'A walk by the river').click();
    await expect(page.getByRole('progressbar', { name: 'Downloading' })).toHaveAttribute('value', /\d/);
    await expect(page.getByText('2.4 MB of 6 MB')).toBeVisible();
    await expect(page.getByText('40%')).toBeVisible();
    await picture(page, 'first-7-downloading');
    release();
  });

  await test.step('the upload is followed to the item', async () => {
    await expect(page.getByRole('progressbar', { name: 'Uploading' })).toHaveAttribute('value', /\d/);
    await picture(page, 'first-8-uploading');
    world.outside.release();
    const item = link(page, 'Open on archive.org');
    await expect(item).toHaveAttribute('href', 'https://archive.org/details/youtube-EXAMPLE0001');
    await picture(page, 'first-9-archived');
    expect(world.outside.items.get('youtube-EXAMPLE0001')?.metadata.collection).toBe('test_collection');
    expect(world.outside.items.get('youtube-EXAMPLE0001')?.files.map(({ name }) => name)).toContain(
      'EXAMPLE0001.mp4'
    );
  });

  await link(page, 'Overview').first().click();
  await expect(page.getByText('Recently archived')).toBeVisible();
  await expect(page.locator('main').getByText('Night train')).toBeVisible();
  await picture(page, 'first-10-overview');

  // Neither the keys nor the login ever reach the log of the server.
  for (const secret of [goodKeys.access, goodKeys.secret, 'EXAMPLEwrong0001', '#t=']) {
    expect(world.printed).not.toContain(secret);
  }
});

test('what is added before the setup is complete starts by itself', async ({ page, world }) => {
  world.publish('EXAMPLE0001', { title: 'A walk by the river' });
  world.install('yt-dlp');
  await world.start();
  await login(page, world);
  await page.goto(`${world.address}/add`);
  await expect(page.getByText('The queue is paused because the setup is not finished.')).toBeVisible();
  await page.getByLabel('Links').fill(watchLink('EXAMPLE0001'));
  await button(page, 'Show preview').click();
  await page.getByRole('radio', { name: 'Test collection' }).check();
  await button(page, 'Archive one video').click();
  await expect(page.getByText('It starts as soon as the setup is finished.')).toBeVisible();
  await link(page, 'A walk by the river').click();
  await expect(page.getByText('Starts as soon as the setup is finished.')).toBeVisible();
  await picture(page, 'waiting-for-setup');

  // As if somebody ran `yt2aorg setup` in a terminal: the page is not touched.
  world.saveKeys();
  world.install('deno', 'ffmpeg');
  await expect(link(page, 'Open on archive.org')).toBeVisible({ timeout: 40_000 });
});
