import { jobId } from '../../fake/data.js';
import { button, expect, heading, link, notice, test } from './fixtures.js';

/** Presses Tab until the element has the focus; fails when it cannot be reached. */
async function tabTo(page, target) {
  for (let i = 0; i < 60; i++) {
    if (await target.evaluate((node) => node === document.activeElement).catch(() => false)) return;
    await page.keyboard.press('Tab');
  }
  throw new Error('the keyboard does not reach this element');
}

/** Moves to a control and uses it. */
async function use(page, target, key = 'Enter') {
  await tabTo(page, target);
  await page.keyboard.press(key);
}

test('the menu can be skipped', async ({ page, app }) => {
  await app.go('/jobs');
  await page.keyboard.press('Tab');
  await expect(link(page, 'Skip to the content')).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.locator('main')).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(page.locator('main nav a').first()).toBeFocused();
});

test('a new page takes the focus to its heading and names itself', async ({ page, app: _app }) => {
  await use(page, link(page, 'Channels').first());
  await expect(heading(page)).toBeFocused();
  await expect(page).toHaveTitle('Channels – YT2Aorg');
});

test.describe('without a mouse', () => {
  test.use({ scenario: 'fresh' });

  test('the setup, a video and a cancelled job', async ({ page, app }) => {
    await use(page, link(page, 'Enter the keys'));
    await expect(heading(page)).toBeFocused();
    await tabTo(page, page.getByLabel('Access key'));
    await page.keyboard.type('EXAMPLEaccess001');
    await page.keyboard.press('Tab');
    await page.keyboard.type('EXAMPLEsecret001');
    await page.keyboard.press('Enter');
    await expect(notice(page, 'Saved.')).toBeFocused();
    await use(page, link(page, 'Finish the setup'));
    app.tick(12);
    await expect(notice(page, 'Everything is ready')).toBeVisible();
    await use(page, link(page, 'Add videos'));

    await tabTo(page, page.getByLabel('Links'));
    await page.keyboard.type('https://www.youtube.com/watch?v=EXAMPLE0009');
    await page.keyboard.press('Enter');
    await page.keyboard.type('https://www.youtube.com/watch?v=EXAMPLE0012');
    await use(page, button(page, 'Show preview'));
    await expect(page.getByText('Checking link 1 of 2')).toBeVisible();
    app.tick(2);
    await expect(page.getByRole('heading', { name: 'Preview' })).toBeFocused();
    await use(page, button(page, 'Archive 2 videos'));
    await expect(page.getByRole('radio', { name: 'Public collection' })).toBeFocused();
    await page.keyboard.press('Space');
    await use(page, button(page, 'Archive 2 videos'));
    await expect(notice(page, '2 jobs were added')).toBeVisible();
    await use(page, page.locator('main ul.panel a').first());
    await expect(heading(page)).toBeFocused();

    await use(page, button(page, 'Cancel the job'));
    await expect(page.getByRole('button', { name: 'Keep it' })).toBeFocused();
    await page.keyboard.press('Tab');
    await page.keyboard.press('Enter');
    await expect(notice(page, 'The job is cancelled.')).toBeFocused();
  });
});

test('a channel is added and removed', async ({ page, app }) => {
  await app.go('/channels/new');
  await tabTo(page, page.getByLabel('Link of the channel or playlist'));
  await page.keyboard.type('https://www.youtube.com/@example');
  await page.keyboard.press('Tab');
  await page.keyboard.type('test_collection');
  await page.keyboard.press('Enter');
  await expect(page.getByRole('progressbar')).toBeVisible();
  app.tick(3);
  await expect(notice(page, 'The channel is watched now.')).toBeVisible();
  await use(page, button(page, 'Remove'));
  await expect(page.getByRole('button', { name: 'Keep it' })).toBeFocused();
  await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await expect(notice(page, 'The channel is no longer watched.')).toBeVisible();
});

test('changes are said once, progress is not', async ({ page, app }) => {
  await app.go(`/jobs/${jobId(1)}`);
  const said = page.getByRole('status');
  app.tick(3);
  await expect(page.getByText('121 MB of 210 MB')).toBeVisible();
  await expect(said).toHaveText('');
  app.tick(8);
  await expect(said).toHaveText('Archived');
});
