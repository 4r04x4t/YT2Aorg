import { button, expect, heading, link, notice, test } from './fixtures.js';

test('a login link opens the page once and leaves the address', async ({ page, server }) => {
  const token = 'A'.repeat(43);
  await page.goto(`${server.address}/login#t=${token}`);
  await expect(heading(page)).toHaveText('Overview');
  expect(new URL(page.url()).hash).toBe('');
  // The token travels once, in the body, and the session stands in a cookie that scripts cannot read.
  const uses = server.log.filter(({ url, headers }) => (url + JSON.stringify(headers)).includes(token));
  expect(uses).toEqual([]);
  expect(server.log.filter(({ body }) => body?.token === token)).toHaveLength(1);
  expect(await page.evaluate(() => document.cookie)).toBe('');
  expect(
    await page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }))
  ).not.toContain(token);

  await page.goBack().catch(() => {});
  await page.context().clearCookies();
  await page.goto(`${server.address}/login#t=${token}`);
  await expect(notice(page, 'This login link does not work')).toBeFocused();
  await expect(notice(page, 'someone else may have')).toBeVisible();
});

test('without a login every address leads to the login page', async ({ page, server }) => {
  await page.goto(`${server.address}/jobs`);
  await expect(heading(page)).toHaveText('Log in');
  await expect(page).toHaveURL(/\/login$/);
  await expect(page.getByText('yt2aorg web login')).toBeVisible();
  // The user pastes the new link into the same tab: only the part behind # changes.
  await page.evaluate(() => (window.location.hash = '#t=good'));
  await expect(heading(page)).toHaveText('Overview');
});

test('somebody who is logged in goes on from the login page', async ({ page, app }) => {
  await page.goto(`${app.address}/login`);
  await expect(heading(page)).toHaveText('Overview');
  // A used link does not end the session that exists.
  await page.goto(`${app.address}/login#t=used`);
  await expect(notice(page, 'This login link does not work')).toBeVisible();
  await link(page, 'Go to the overview').click();
  await expect(heading(page)).toHaveText('Overview');
});

test('a server that does not answer is asked again with the same link', async ({ page, server }) => {
  await page.goto(`${server.address}/login`);
  await expect(heading(page)).toHaveText('Log in');
  await page.route('**/api/v1/login', (route) => route.abort(), { times: 1 });
  await page.evaluate(() => (window.location.hash = '#t=good'));
  await expect(notice(page, 'The server does not answer')).toBeVisible();
  await button(page, 'Try again').click();
  await expect(heading(page)).toHaveText('Overview');
});

test('a server that cannot use the link does not blame it', async ({ page, server }) => {
  await page.route('**/api/v1/login', (route) =>
    route.fulfill({ status: 500, json: { error: { code: 'internal', field: null, params: {} } } })
  );
  await page.goto(`${server.address}/login#t=good`);
  await expect(notice(page, 'The server could not log you in')).toBeFocused();
  await expect(page.getByText('This login link does not work')).toHaveCount(0);
  await expect(page.getByText('someone else may have')).toHaveCount(0);
  await page.unroute('**/api/v1/login');
  await button(page, 'Try again').click();
  await expect(heading(page)).toHaveText('Overview');
});

test('too many attempts say how long to wait', async ({ page, server }) => {
  await page.route('**/api/v1/login', (route) =>
    route.fulfill({
      status: 429,
      headers: { 'Retry-After': '60' },
      json: { error: { code: 'rate_limited', field: null, params: { seconds: 60 } } }
    })
  );
  await page.goto(`${server.address}/login#t=good`);
  await expect(notice(page, 'Wait one minute')).toBeVisible();
});

test('the language follows the browser and can be chosen before the login', async ({ page, server }) => {
  server.api.language = null;
  await page.goto(`${server.address}/login`);
  await expect(page.locator('html')).toHaveAttribute('lang', 'en');
  await page.getByRole('radio', { name: 'Magyar' }).check();
  await expect(heading(page)).toHaveText('Bejelentkezés');
  await expect(page.locator('html')).toHaveAttribute('lang', 'hu');
  await page.evaluate(() => (window.location.hash = '#t=good'));
  await expect(heading(page)).toHaveText('Áttekintés');
  // The server learns the choice, so another browser gets it too.
  await expect.poll(() => server.api.language).toBe('hu');
});

test('logging out ends the session here or everywhere', async ({ page, app }) => {
  await app.go('/settings');
  await button(page.locator('main'), 'Log out').click();
  await expect(page.getByText('You are logged out.')).toBeVisible();
  expect(app.server.api.sessions.size).toBe(0);
  await page.goto(`${app.address}/settings`);
  await expect(heading(page)).toHaveText('Log in');

  await page.goto(`${app.address}/login#t=good`);
  await expect(heading(page)).toHaveText('Overview');
  await app.go('/settings');
  await button(page, 'Log out everywhere').click();
  await expect(page.getByText('You are logged out.')).toBeVisible();
});

test('a logout everywhere that cannot be stored is no logout', async ({ page, app }) => {
  await app.go('/settings');
  await page.route('**/api/v1/sessions', (route) =>
    route.fulfill({ status: 500, json: { error: { code: 'internal', field: null, params: {} } } })
  );
  await button(page, 'Log out everywhere').click();
  await expect(notice(page, 'Nobody was logged out')).toBeFocused();
  await expect(heading(page)).toHaveText('Settings');
  await page.unroute('**/api/v1/sessions');
  await button(page, 'Log out everywhere').click();
  await expect(page.getByText('You are logged out.')).toBeVisible();
});

test.describe('in Hungarian', () => {
  test.use({ locale: 'hu-HU', language: null });

  test('the page starts in the language of the browser', async ({ page, server }) => {
    await page.goto(`${server.address}/login`);
    await expect(heading(page)).toHaveText('Bejelentkezés');
    await expect(page).toHaveTitle('Bejelentkezés – YT2Aorg');
  });
});
