import { jobId } from '../../fake/data.js';
import { button, expect, heading, link, notice, test } from './fixtures.js';

const offline = (page) => notice(page, 'The server does not answer');

test('offline: the data stays, writing rests, and everything comes back', async ({ page, app }) => {
  await app.go(`/jobs/${jobId(0)}`);
  await expect(page.getByText('Updates arrive at once.')).toBeVisible();
  app.server.setDown(true);
  await expect(offline(page)).toBeVisible();
  await expect(page.getByText('38%')).toBeVisible();
  await expect(button(page, 'Cancel the job')).toHaveAttribute('aria-disabled', 'true');
  await button(page, 'Cancel the job').click({ force: true });
  await expect(page.getByRole('dialog')).toBeHidden();
  app.tick(2);
  app.server.setDown(false);
  await expect(offline(page)).toBeHidden({ timeout: 20_000 });
  await expect(page.getByText('205 MB of 419 MB')).toBeVisible();
  await expect(button(page, 'Cancel the job')).not.toHaveAttribute('aria-disabled');
});

test('a lookup that takes long is asked for now and then, not without a pause', async ({ page, app }) => {
  const asked = (part) =>
    app.server.log.filter(({ method, url }) => method === 'GET' && url.includes(part)).length;
  await app.go('/add');
  await page.getByLabel('Links').fill('https://www.youtube.com/watch?v=EXAMPLE0009');
  await button(page, 'Show preview').click();
  await expect(page.getByText('Checking link')).toBeVisible();
  await page.waitForTimeout(2000);
  expect(asked('/previews/')).toBeLessThan(5);

  await app.go('/channels/new');
  await page.getByLabel('Link of the channel or playlist').fill('https://www.youtube.com/@example');
  await page.getByLabel('Collection on archive.org').fill('test_collection');
  await button(page, 'Watch this channel').click();
  await expect(page.getByRole('progressbar')).toBeVisible();
  await page.waitForTimeout(2000);
  expect(asked('/channel-requests/')).toBeLessThan(5);
});

test('a page that opens while nobody answers can be asked again', async ({ page, app }) => {
  await page.route('**/api/v1/session', (route) => route.abort());
  await page.goto(`${app.address}/jobs`);
  await expect(page.getByText('This page could not be loaded.')).toBeVisible();
  await page.unroute('**/api/v1/session');
  await button(page, 'Try again').click();
  await expect(heading(page)).toHaveText('Queue and history');
});

test('a page of the program can fail while the menu works', async ({ page, app }) => {
  await page.route('**/api/v1/channels?*', (route) =>
    route.fulfill({ status: 500, json: { error: { code: 'internal', field: null, params: {} } } })
  );
  await app.go('/channels');
  await expect(page.getByText('Something went wrong on the server.')).toBeVisible();
  await page.unroute('**/api/v1/channels?*');
  await button(page, 'Try again').click();
  await expect(link(page, 'Add a channel')).toBeVisible();
});

test('a new version of the server is offered', async ({ page, app }) => {
  await expect(page.getByText('Updates arrive at once.')).toBeVisible();
  app.server.api.build = 'another build 000';
  app.server.closeStreams();
  await expect(notice(page, 'The server was updated.')).toBeVisible({ timeout: 20_000 });
  await button(page, 'Reload').click();
  await expect(heading(page)).toHaveText('Overview');
  await expect(notice(page, 'The server was updated.')).toBeHidden();
});

test('a session that ends in the middle of work leads to the login page', async ({ page, app }) => {
  await app.go('/add');
  await page.getByLabel('Links').fill('https://www.youtube.com/watch?v=EXAMPLE0009');
  app.server.api.sessions.clear();
  await button(page, 'Show preview').click();
  await expect(page.getByText('Your login has ended.')).toBeVisible();
  // Whoever logs in next must not see what the last one typed.
  await page.evaluate(() => (window.location.hash = '#t=good'));
  await expect(heading(page)).toHaveText('Overview');
  await link(page, 'Add').first().click();
  await expect(page.getByLabel('Links')).toHaveValue('');
});

test('a hidden page ends its stream when somebody logs out everywhere', async ({ page, app }) => {
  await expect(page.getByText('Updates arrive at once.')).toBeVisible();
  app.server.api.sessions.clear();
  app.server.api.emit('bye', { reason: 'logged_out' });
  await expect(page.getByText('Your login has ended.')).toBeVisible();
});

test.describe('without an event stream', () => {
  test.use({ scenario: 'polling' });

  test('the page asks every few seconds', async ({ page, app }) => {
    await app.go(`/jobs/${jobId(0)}`);
    await expect(page.getByText('this page refreshes every few seconds')).toBeVisible();
    await expect(page.getByText('38%')).toBeVisible();
    app.tick(2);
    await expect(page.getByText('205 MB of 419 MB')).toBeVisible({ timeout: 8000 });
  });
});

test.describe('when the first answer gets lost', () => {
  test.use({ scenario: 'lost' });

  test('archiving again shows the first result', async ({ page, app }) => {
    await app.go('/add');
    const show = button(page, 'Show preview');
    await page.getByLabel('Links').fill('https://www.youtube.com/watch?v=EXAMPLE0009');
    await show.click();
    await expect(notice(page, 'it is not certain whether this was done')).toBeVisible();
    await show.click();
    await expect(page.getByText('Checking link')).toBeVisible();
    app.tick();
    await button(page, 'Archive one video').click();
    await expect(notice(page, 'it is not certain whether this was done')).toBeVisible();
    expect(app.server.api.jobs).toHaveLength(1);
    await button(page, 'Archive one video').click();
    await expect(notice(page, 'One job was added to the queue.')).toBeVisible();
    expect(app.server.api.jobs).toHaveLength(1);
  });
});

test.describe('when every write fails', () => {
  test.use({ scenario: 'errors' });

  test('each code has a sentence', async ({ page, app }) => {
    await app.go(`/jobs/${jobId(4)}`);
    const seen = new Set();
    for (let i = 0; i < 10; i++) {
      await button(page, 'Try again').click();
      await expect(page.locator('.notice[class*=error]').last()).toBeFocused();
      const text = await page.locator('.notice:focus').textContent();
      expect(text).not.toMatch(/web\.|undefined|\{/);
      seen.add(text?.trim());
    }
    expect(seen.size).toBeGreaterThan(8);
  });
});
