import { example } from '../../fake/fixtures.js';
import { button, expect, heading, link, test } from './fixtures.js';

test.describe('text of other people', () => {
  test.use({ scenario: 'large' });

  test('is text, whatever it looks like', async ({ page, app }) => {
    await app.go('/jobs');
    const title = '<script>alert("title")</script><b>bold</b>';
    await expect(page.getByText(title)).toBeVisible();
    await expect(page.locator('main b')).toHaveCount(0);
    await page.getByText(title).click();
    await expect(heading(page)).toHaveText(title);
    await app.go(`/channels/${app.server.api.channels[0].id}`);
    await expect(page.getByText(title)).toBeVisible();
    await expect(page.getByText('رحلة إلى الميناء القديم عند الفجر').first()).toHaveCSS('direction', 'rtl');
  });
});

test('addresses that are no web pages do not become links', async ({ page, app }) => {
  const [job] = app.server.api.jobs.filter((one) => one.state === 'done');
  job.url = 'javascript:alert(1)';
  job.item_url = 'https://archive.org.example.net/details/x';
  await app.go(`/jobs/${job.id}`);
  await expect(page.getByText('javascript:alert(1)')).toBeVisible();
  await expect(page.locator('a[href^="javascript:"]')).toHaveCount(0);
  await expect(link(page, 'Open on archive.org')).toHaveCount(0);
});

test('links to other places say so and tell them nothing', async ({ page, app }) => {
  await app.go('/settings');
  for (const outer of await page.locator('main a[target=_blank]').all()) {
    await expect(outer).toHaveAttribute('rel', 'noopener noreferrer');
    await expect(outer).toContainText('(opens in a new tab)');
  }
  const licenses = await page.request.get(`${app.address}/licenses.txt`);
  expect(await licenses.text()).toContain('svelte');
});

test('the page has no inline script or style and comes with the policy', async ({ page, app }) => {
  const answer = await page.request.get(app.address);
  const html = await answer.text();
  expect(html).not.toMatch(/<script(?![^>]*\ssrc=)|<style|\sstyle=|\son\w+=/i);
  expect(html).not.toMatch(/https?:\/\//);
  expect(answer.headers()['content-security-policy']).toContain("default-src 'none'");
});

test.describe('the policy is in force', () => {
  test.use({ provoked: /TrustedHTML/ });

  test('so a harmful title could not become part of the page', async ({ page, app }) => {
    await app.go('/');
    const blocked = await page.evaluate(() => {
      try {
        document.body.insertAdjacentHTML('beforeend', '<i>x</i>');
        return false;
      } catch {
        window.violations = [];
        return true;
      }
    });
    expect(blocked).toBe(true);
    await page.evaluate(() => (window.violations = []));
  });
});

test('keys never leave the form except to the server', async ({ page, app }) => {
  const { request } = example('keys.put.json');
  await app.go('/settings/archive-keys');
  await button(page, 'Replace the keys').click();
  await page.getByLabel('Access key').fill(request.body.access_key);
  await page.getByLabel('Secret key', { exact: true }).fill(request.body.secret_key);
  await page.getByLabel('Secret key', { exact: true }).press('Enter');
  await expect(page.getByText('Saved. archive.org accepts the keys.')).toBeVisible();
  const kept = await page.evaluate(
    () => document.documentElement.outerHTML + JSON.stringify({ ...localStorage })
  );
  expect(kept).not.toContain(request.body.secret_key);
  expect(kept).not.toContain(request.body.access_key);
  const carriers = app.server.log.filter((entry) => JSON.stringify(entry).includes(request.body.secret_key));
  expect(carriers.map(({ method, url }) => `${method} ${url}`)).toEqual([
    'PUT /api/v1/settings/archive-keys'
  ]);
  await button(page, 'Replace the keys').click();
  await expect(page.getByLabel('Access key')).toHaveValue('');
});

test.describe('a user who is no administrator', () => {
  test.use({ scenario: 'user' });

  test('sees own jobs and nothing about the server', async ({ page, app }) => {
    await expect(page.getByText('Queue: working')).toBeVisible();
    await expect(page.getByRole('heading', { name: 'Server' })).toHaveCount(0);
    await link(page, 'Show the details').click();
    await link(page, 'Too large for the server').click();
    await expect(page.getByText('Only the administrator of this server can solve this.')).toBeVisible();
    await expect(page.getByText('Technical details')).toHaveCount(0);
    const failed = app.server.api.jobs.find((job) => job.title === 'Stopped twice');
    await app.go(`/jobs/${failed.id}`);
    await expect(page.getByText('ask the administrator of this server')).toBeVisible();
    await app.go(`/jobs/${app.server.api.jobs.find((job) => job.owner.local).id}`);
    await expect(heading(page)).toHaveText('This job does not exist');
  });

  test('has no page for keys and setup', async ({ page, app }) => {
    await app.go('/settings');
    await expect(page.getByRole('heading', { name: 'archive.org keys' })).toHaveCount(0);
    await expect(page.getByRole('heading', { name: 'Settings of the server' })).toHaveCount(0);
    await expect(button(page, 'Log out everywhere')).toBeVisible();
    for (const path of ['/settings/archive-keys', '/setup']) {
      await app.go(path);
      await expect(page.getByText('Only administrators can do this.')).toBeVisible();
    }
  });

  test('cannot check a channel every minute', async ({ page, app }) => {
    await app.go(`/channels/${app.server.api.channels[0].id}`);
    app.server.api.channels[0].interval_seconds = 60;
    await page.getByLabel('Collection on archive.org').fill('other');
    await button(page, 'Save').click();
    await expect(page.getByText('A channel can be checked every 5 minutes at most.')).toBeVisible();
  });
});
