import { accessible, button, expect, link, notice, picture, ready, test, watchLink } from './fixtures.js';

const chosen = (page) => page.getByLabel('Comments').locator('option:checked');

test('comments follow the settings, and the job says what the item holds and lacks', async ({
  page,
  world
}) => {
  world.configure('comments: top\ncomments_limit: 40\nchat: messages');
  world.publish('EXAMPLE0001', { title: 'Night train', comments: 3 });
  const robot = "Sign in to confirm you're not a bot. Use --cookies for the authentication.";
  world.publish('EXAMPLE0002', { title: 'Old bridge', comments: 7, robot });
  await ready(page, world);

  const archive = async (id, title) => {
    await page.goto(`${world.address}/add`);
    await page.getByLabel('Links').fill(watchLink(id));
    await button(page, 'Show preview').click();
    await expect(chosen(page)).toHaveText('save the most relevant ones');
    await expect(page.getByText('There is no chat with this video.')).toBeVisible();
    await page.getByRole('radio', { name: 'Test collection' }).check();
    await button(page, 'Archive one video').click();
    await link(page, title).click();
    await expect(link(page.locator('main'), 'Open on archive.org')).toBeVisible({ timeout: 60_000 });
  };

  await archive('EXAMPLE0001', 'Night train');
  await expect(page.getByText('3 saved', { exact: true })).toBeVisible();
  expect(world.outside.items.get('youtube-EXAMPLE0001')?.files.map(({ name }) => name)).toContain(
    'EXAMPLE0001.comments.html'
  );
  await picture(page, 'extras-done');
  await accessible(page);
  const address = page.url();

  await archive('EXAMPLE0002', 'Old bridge');
  await expect(notice(page, 'not everything that belongs next to it')).toBeVisible();
  await expect(page.getByText('Not saved: the site asked for a bot check.')).toBeVisible();
  await picture(page, 'extras-gap');

  // Titles and no IDs, and the video that was archived last stands first.
  await page.goto(world.address);
  const recent = page.locator('section', { hasText: 'Recently archived' }).locator('.title');
  await expect(recent).toHaveText(['Old bridge', 'Night train']);

  // It is stored with the job, so a restart loses nothing. The page leaves first: it would
  // ask the stopped server and report that.
  await page.goto('about:blank');
  await world.stop();
  await world.start();
  await page.goto(address);
  await expect(page.getByText('3 saved', { exact: true })).toBeVisible();

  await page.goto(`${world.address}/channels/new`);
  await expect(chosen(page)).toHaveText('server default: save the most relevant ones');
  await expect(page.getByText('At most 40 per video.')).toBeVisible();
});
