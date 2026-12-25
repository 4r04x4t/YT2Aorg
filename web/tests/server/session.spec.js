import { chmodSync } from 'node:fs';
import { join } from 'node:path';
import { button, expect, heading, link, login, notice, picture, ready, test, watchLink } from './fixtures.js';

const day = 24 * 3600 * 1000;
const earlier = (time, by) => new Date(Date.parse(time) - by).toISOString();
const offline = (page) => notice(page, 'The server does not answer');
const ended = (page) => page.getByText('Your login has ended. Log in again to go on.');

test.describe('while the page is open', () => {
  // While the server is away, nobody answers, or it says that it stops; an ended login is refused once.
  test.use({ provoked: /net::ERR_| 503$|^\/api\/v1\/(session|events|overview|jobs\S*) 401$/ });

  test('the server restarts: the page says so, comes back, and the login stays', async ({ page, world }) => {
    world.publish('EXAMPLE0001', { title: 'A walk by the river' });
    await ready(page, world);
    await page.goto(`${world.address}/jobs`);
    await expect(page.getByText('Updates arrive at once.')).toBeVisible();
    await world.stop();
    await expect(offline(page)).toBeVisible();
    await expect(button(page, 'Log out')).toBeDisabled();
    await picture(page, 'offline');

    await world.start();
    await expect(offline(page)).toBeHidden({ timeout: 40_000 });
    await expect(page.getByText('Updates arrive at once.')).toBeVisible();
    // The stream is a new one, and it works: a job from the terminal arrives without a reload.
    await world.command('jobs', 'add', '--collection', 'test_collection', watchLink('EXAMPLE0001'));
    await expect(link(page, 'A walk by the river')).toBeVisible();
  });

  test('a job goes on after a restart in the middle of its download', async ({ page, world }) => {
    world.publish('EXAMPLE0001', { title: 'A walk by the river' });
    await ready(page, world);
    const release = world.holdDownload('EXAMPLE0001');
    await world.command('jobs', 'add', '--collection', 'test_collection', watchLink('EXAMPLE0001'));
    await page.goto(`${world.address}/jobs`);
    await link(page, 'A walk by the river').click();
    await expect(page.getByText('40%')).toBeVisible();
    await world.stop();
    await expect(offline(page)).toBeVisible();
    release();
    await world.start();
    await expect(link(page, 'Open on archive.org')).toBeVisible({ timeout: 60_000 });
  });

  test('a login that got too old ends, and a new link leads back', async ({ page, world }) => {
    await ready(page, world);
    await world.stop();
    world.changeSessions((session) => {
      for (const at of ['created_at', 'last_seen', 'expires_at']) {
        session[at] = earlier(session[at], 31 * day);
      }
    });
    await world.start();
    await expect(ended(page)).toBeVisible({ timeout: 40_000 });
    await expect(heading(page)).toHaveText('Log in');
    await picture(page, 'login-ended');
    await login(page, world);
    await expect(heading(page)).toHaveText('Overview');
  });

  test('a login that nobody used for a week ends too', async ({ page, world }) => {
    await ready(page, world);
    await world.stop();
    world.changeSessions((session) => (session.last_seen = earlier(session.last_seen, 7 * day)));
    await world.start();
    await expect(ended(page)).toBeVisible({ timeout: 40_000 });
  });

  test('logging out everywhere ends the other browser at once', async ({ page, world, browser }) => {
    await ready(page, world);
    const other = await browser.newContext({ locale: 'en-GB' });
    const second = await other.newPage();
    await login(second, world);
    await second.goto(`${world.address}/settings`);
    await expect(second.getByText('2 browsers are logged in with your account.')).toBeVisible();
    await button(second, 'Log out everywhere').click();
    await expect(second.getByText('You are logged out.')).toBeVisible();
    // At once: the stream says it, and not only the next question after some seconds.
    await expect(ended(page)).toBeVisible({ timeout: 4000 });
    await other.close();
  });
});

test.describe('login links', () => {
  test.use({ provoked: /^\/api\/v1\/(login|session|overview|settings\S*) 401$/ });

  test('a link works once, and a logout ends the session', async ({ page, world }) => {
    await world.start();
    await page.goto(world.address);
    await expect(heading(page)).toHaveText('Log in');
    await expect(page.getByText('yt2aorg web login')).toBeVisible();
    await picture(page, 'login');

    const once = await world.loginLink();
    await page.goto(once);
    await expect(heading(page)).toHaveText('Finish the setup');
    expect(page.url()).not.toContain('#');
    const [cookie] = await page.context().cookies();
    expect(cookie).toMatchObject({ httpOnly: true, sameSite: 'Strict', path: '/' });
    expect(cookie?.name).toMatch(/^yt2aorg_[0-9a-f]{8}$/);
    expect(await page.evaluate(() => document.cookie)).toBe('');

    await link(page, 'Settings').first().click();
    await button(page.locator('main'), 'Log out').click();
    await expect(page.getByText('You are logged out.')).toBeVisible();
    await page.goto(once);
    await expect(notice(page, 'This login link does not work')).toBeVisible();
    await picture(page, 'login-refused');
    await page.goto(`${world.address}/settings`);
    await expect(heading(page)).toHaveText('Log in');
  });

  test('without a server the command says how to start it', async ({ world }) => {
    const { code, text } = await world.command('web', 'login');
    expect(code).toBe(1);
    expect(text).toContain('No server with a web interface is running');
    expect(text).toMatch(/^ {2}env YT2AORG_HOME=\S+ IA_CONFIG_FILE=\S+ yt2aorg serve$/m);
  });
});

test.describe('when the logins cannot be stored, as on a full disk', () => {
  test.use({ provoked: /^\/api\/v1\/sessions 500$|^\/api\/v1\/session 401$/ });

  test('a login works, and a logout everywhere never pretends', async ({ page, world, browser }) => {
    await ready(page, world);
    const other = await browser.newContext({ locale: 'en-GB' });
    const second = await other.newPage();
    const folder = join(world.data, 'web');
    chmodSync(folder, 0o500);
    try {
      await login(second, world);
      await expect(heading(second)).toHaveText('Overview');
      await page.goto(`${world.address}/settings`);
      await button(page, 'Log out everywhere').click();
      await expect(notice(page, 'Nobody was logged out')).toBeFocused();
      await second.reload();
      await expect(heading(second)).toHaveText('Overview');
    } finally {
      chmodSync(folder, 0o700);
    }
    await second.goto('about:blank');
    await button(page, 'Log out everywhere').click();
    await expect(page.getByText('You are logged out.')).toBeVisible();
    await world.stop();
    await world.start();
    await second.goto(world.address);
    await expect(heading(second)).toHaveText('Log in');
    await other.close();
  });
});

test('the language is chosen for the account and outlives a restart', async ({ page, world, browser }) => {
  await ready(page, world);
  await page.goto(`${world.address}/settings`);
  await page.getByRole('radio', { name: 'Magyar' }).check();
  await expect(heading(page)).toHaveText('Beállítások');
  await expect(page.locator('html')).toHaveAttribute('lang', 'hu');
  await expect.poll(() => world.exists('web', 'sessions.json')).toBe(true);
  await page.goto('about:blank');
  await world.stop();
  await world.start();
  const other = await browser.newContext({ locale: 'en-GB' });
  const second = await other.newPage();
  await login(second, world);
  await expect(heading(second)).toHaveText('Áttekintés');
  await other.close();
});
