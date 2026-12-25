import { button, expect, heading, test } from './fixtures.js';

test('an administrator sees, tests and switches the routes', async ({ page, app }) => {
  await app.go('/settings');
  await page.getByRole('link', { name: 'Show and test them' }).click();
  await expect(heading(page)).toHaveText('Routes to the video sites');
  await expect(page.getByText('proxy.example:1080')).toBeVisible();
  await expect(page.getByText('Rests for youtube.com until')).toBeVisible();
  await expect(page.getByText('refuses the user name or the password').first()).toBeVisible();

  await button(page, 'Test home').click();
  await expect(page.getByText('It works. The answer came after 184 ms.')).toBeVisible();
  await expect(page.getByText('8.8.4.4')).toBeVisible();
  await button(page, 'Test office').click();
  await expect(page.getByText('It does not work.')).toBeVisible();

  await button(page, 'Switch off direct').click();
  await expect(button(page, 'Switch on direct')).toBeVisible();
  await button(page, 'Switch off home').click();
  await button(page, 'Switch off office').click();
  await expect(page.getByText('All routes are switched off')).toBeVisible();
  await button(page, 'Switch on home').click();
  await expect(page.getByText('All routes are switched off')).toHaveCount(0);
});

test('without routes the page says how downloads connect', async ({ page, app }) => {
  app.server.api.siteRoutes = [];
  await app.go('/settings/routes');
  await expect(page.getByText('No routes are set up')).toBeVisible();
  await expect(page.getByRole('link', { name: /How to set up routes/ })).toHaveAttribute(
    'href',
    /config\.md#routes$/
  );
});

test('a VPN shows the line of a mistake and what has no effect', async ({ page, app }) => {
  const vpn = { kind: 'wireguard', via: null, line: null, ignored: [], rests: [] };
  app.server.api.siteRoutes = [
    { ...vpn, name: 'vienna', state: 'broken', problem: 'profile_invalid', line: 7 },
    {
      ...vpn,
      name: 'oslo',
      state: 'up',
      problem: null,
      via: 'vpn.example:51820',
      ignored: ['PostUp', 'Table']
    }
  ];
  await app.go('/settings/routes');
  await expect(page.getByText('See line 7 of the file.')).toBeVisible();
  await expect(page.getByText('Without effect in its file: PostUp, Table.')).toBeVisible();
  await expect(page.getByText('vpn.example:51820')).toBeVisible();
});
