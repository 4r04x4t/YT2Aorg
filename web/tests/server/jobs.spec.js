import { existsSync } from 'node:fs';
import { goodKeys } from './outside.js';
import {
  accessible,
  add,
  button,
  expect,
  heading,
  link,
  notice,
  picture,
  ready,
  test,
  watchLink
} from './fixtures.js';

/** Whether rejected keys hold the whole queue, or stop only the job that met them. */
const holdsTheQueue = existsSync(new URL('../../../internal/core/app/queue_hold.go', import.meta.url));

test('a blocked job shows the command that helps, and the command works', async ({ page, world }) => {
  world.publish('EXAMPLE0001', { title: 'A walk by the river' });
  // An upload that broke off long ago: the item is there, but holds no video.
  world.outside.addEmptyItem('youtube-EXAMPLE0001', watchLink('EXAMPLE0001'));
  await ready(page, world);
  await add(page, world, [watchLink('EXAMPLE0001')]);
  await link(page, 'A walk by the river').click();
  await expect(page.getByText('The item exists on archive.org but holds no video.')).toBeVisible();
  await expect(link(page, /youtube-EXAMPLE0001|Open the item|Open on archive.org/).first()).toHaveAttribute(
    'href',
    'https://archive.org/details/youtube-EXAMPLE0001'
  );
  const command = await page.locator('main code', { hasText: 'jobs retry --item-is-mine' }).textContent();
  await picture(page, 'job-blocked');
  await accessible(page);

  await link(page, 'Overview').first().click();
  await expect(page.getByText('One job has stopped and needs you')).toBeVisible();
  await picture(page, 'overview-blocked');
  await link(page, 'Show the details').click();
  await expect(page.locator('main').getByText('A walk by the river')).toBeVisible();

  // The user copies the command into a terminal, exactly as it stands there.
  const { code, text } = await world.type(command ?? '');
  expect(code, text).toBe(0);
  // The same job completes the item, so nothing is left to do for the user.
  await link(page, 'A walk by the river').click();
  await expect(link(page, 'Open on archive.org')).toBeVisible();
  expect(world.outside.items.get('youtube-EXAMPLE0001')?.files.map(({ name }) => name)).toContain(
    'EXAMPLE0001.mp4'
  );
  await link(page, 'Overview').first().click();
  await expect(page.getByText('Nothing needs your attention.')).toBeVisible();
});

test('a job is cancelled, tried again, blocked and archived in the end', async ({ page, world }) => {
  const title = 'A walk by the river';
  world.publish('EXAMPLE0001', { title });
  await ready(page, world);
  const release = world.holdDownload('EXAMPLE0001');
  await add(page, world, [watchLink('EXAMPLE0001')]);
  await link(page, title).click();
  await expect(page.getByText('40%')).toBeVisible();

  await test.step('cancel, with a question first', async () => {
    await button(page, 'Cancel the job').click();
    const dialog = page.getByRole('dialog');
    await expect(dialog.getByRole('button', { name: 'Keep it' })).toBeFocused();
    await picture(page, 'job-cancel');
    await page.keyboard.press('Escape');
    await expect(dialog).toBeHidden();
    await expect(page.getByText('40%')).toBeVisible();
    await button(page, 'Cancel the job').click();
    await dialog.getByRole('button', { name: 'Cancel the job' }).click();
    await expect(notice(page, 'The job is cancelled.')).toBeVisible();
    release();
  });

  await test.step('an age check stops the job', async () => {
    const fail = 'Sign in to confirm your age. This video may be inappropriate for some users.';
    world.publish('EXAMPLE0001', { title, fail });
    await button(page, 'Try again').click();
    await expect(page.getByText(/^The video is age-restricted, and there is no login/)).toBeVisible();
    await picture(page, 'job-age');
  });

  await test.step('the check is gone, and somebody tries again', async () => {
    world.publish('EXAMPLE0001', { title });
    await button(page, 'Try again').click();
    await expect(link(page, 'Open on archive.org')).toBeVisible();
  });

  await link(page, 'Queue').first().click();
  await expect(heading(page)).toHaveText('Queue and history');
  await link(page, 'History').click();
  await expect(page.locator('main').getByText(title)).toBeVisible();
  await picture(page, 'jobs-history');
  await accessible(page);
  await page.getByLabel('Search by link or job ID').fill('nothing like this');
  await expect(page.getByText('No job matches your search.')).toBeVisible();
});

test('a job that the server repeats by itself says when', async ({ page, world }) => {
  world.publish('EXAMPLE0001', { title: 'A walk by the river' });
  await ready(page, world);
  await page.goto(`${world.address}/add`);
  await page.getByLabel('Links').fill(watchLink('EXAMPLE0001'));
  await button(page, 'Show preview').click();
  await page.getByRole('radio', { name: 'Test collection' }).check();
  world.publish('EXAMPLE0001', { title: 'A walk by the river', fail: 'Video unavailable' });
  await button(page, 'Archive one video').click();
  await link(page, 'A walk by the river').click();
  await expect(page.getByText('The video was removed, is private, or is not available')).toBeVisible();
  await expect(page.getByText(/^The server tries again by itself at .*\.$/)).toBeVisible();
  await picture(page, 'job-paused');
});

test('keys that archive.org no longer accepts are replaced in the browser', async ({ page, world }) => {
  world.publish('EXAMPLE0001', { title: 'A walk by the river' });
  await ready(page, world);
  world.outside.keys = { access: 'EXAMPLEaccess002', secret: 'EXAMPLEsecret002' };
  await add(page, world, [watchLink('EXAMPLE0001')]);
  await link(page, 'A walk by the river').click();
  if (holdsTheQueue) {
    await expect(page.getByText('archive.org did not accept the upload keys.')).toBeVisible();
    await expect(page.getByText('Goes on by itself when the problem of the server is solved.')).toBeVisible();
  } else await expect(button(page, 'Try again')).toBeVisible();
  await picture(page, 'job-keys-rejected');

  await page.goto(`${world.address}/settings/archive-keys`);
  await expect(page.getByText('Keys are set, but archive.org rejects them. Enter new ones.')).toBeVisible();
  await picture(page, 'keys-rejected');
  await page.getByLabel('Access key').fill(world.outside.keys.access);
  await page.getByLabel('Secret key', { exact: true }).fill(world.outside.keys.secret);
  await button(page, 'Check and save').click();
  await expect(notice(page, 'Saved. archive.org accepts the keys.')).toBeVisible();
  await page.reload();
  await expect(page.getByText('Keys are set, and archive.org accepts them.')).toBeVisible();
  await page.goto(`${world.address}/jobs`);
  if (!holdsTheQueue) await link(page, 'Needs attention').click();
  await link(page, 'A walk by the river').click();
  if (!holdsTheQueue) await button(page, 'Try again').click();
  // A held queue goes on at once, not after its pause of 15 minutes.
  await expect(link(page, 'Open on archive.org')).toBeVisible();
  for (const secret of [goodKeys.secret, world.outside.keys.secret]) {
    expect(world.printed).not.toContain(secret);
  }
});
