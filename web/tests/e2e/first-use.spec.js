import { button, expect, heading, link, notice, test } from './fixtures.js';

test.use({ scenario: 'fresh' });

test('from nothing to the first archived video', async ({ page, app }) => {
  // An administrator of a server without anything starts with the setup.
  await expect(heading(page)).toHaveText('Finish the setup');
  await expect(page.getByText('1 of 5 required parts are ready')).toBeVisible();
  await expect(page.getByText('You can add links as soon as yt-dlp is installed.')).toBeVisible();
  await expect(page.getByText('21.5 GB free')).toBeVisible();
  await expect(page.getByText('setup --skip-keys')).toHaveCount(1);
  await expect(page.getByText('apt install -y ffmpeg')).toBeVisible();

  await link(page, 'Enter the keys').click();
  await expect(heading(page)).toHaveText('archive.org keys');
  await expect(heading(page)).toBeFocused();
  const access = page.getByLabel('Access key');
  const secret = page.getByLabel('Secret key', { exact: true });
  const save = button(page, 'Check and save');

  await save.click();
  await expect(access).toBeFocused();
  await expect(access).toHaveAccessibleDescription(/Enter both keys/);

  await access.fill('REJECTED0000');
  await secret.fill('EXAMPLEsecret001');
  await save.click();
  await expect(notice(page, 'archive.org did not accept these keys')).toBeFocused();
  await expect(access).toHaveValue('REJECTED0000');
  await expect(secret).toHaveValue('');

  await access.fill(' EXAMPLEaccess001 ');
  await secret.fill('EXAMPLEsecret001');
  await button(page, 'Show the secret key').click();
  await expect(secret).toHaveAttribute('type', 'text');
  await save.click();
  await expect(notice(page, 'Saved. archive.org accepts the keys.')).toBeFocused();
  await expect(page.getByLabel('Access key')).toHaveCount(0);
  expect(app.server.log.at(-1)?.url).not.toContain('EXAMPLE');

  await link(page, 'Finish the setup').click();
  const cards = page.locator('main li h2');
  const places = await cards.allTextContents();
  // yt-dlp and Deno appear; the cards stay where they are.
  app.tick(6);
  await expect(page.getByText('4 of 5 required parts are ready')).toBeVisible();
  await expect(page.getByText('You can already add links; they wait in the queue.')).toBeVisible();
  expect(await cards.allTextContents()).toEqual(places);
  app.tick(6);
  await expect(notice(page, 'Everything is ready')).toBeVisible();

  await link(page, 'Add videos').click();
  await page.getByLabel('Links').fill('https://www.youtube.com/watch?v=EXAMPLE0009');
  await button(page, 'Show preview').click();
  await expect(page.getByText('Checking link 1 of 1')).toBeVisible();
  app.tick();
  await button(page, 'Archive one video').click();
  await expect(notice(page, 'One job was added to the queue.')).toBeVisible();
  await link(page, 'A walk by the river').click();
  await expect(heading(page)).toHaveText('A walk by the river');
  await expect(page.getByText('Starts as soon as it is its turn.')).toBeVisible();

  app.tick(4);
  await expect(page.getByText('Downloading')).toBeVisible();
  await expect(page.getByRole('progressbar', { name: 'Downloading' })).toHaveAttribute('value', /\d+/);
  app.tick(40);
  await expect(link(page, 'Open on archive.org')).toHaveAttribute(
    'href',
    'https://archive.org/details/youtube-EXAMPLE0009'
  );
});

test('links can be added before the setup is finished', async ({ page, app }) => {
  await app.go('/add');
  await expect(page.getByText('The queue is paused because the setup is not finished.')).toBeVisible();
  // Nobody should paste a list first and then learn that it does not work yet.
  await expect(notice(page, 'cannot look up links yet because yt-dlp is missing')).toBeVisible();
  await page.getByLabel('Links').fill('https://www.youtube.com/watch?v=EXAMPLE0009');
  await button(page, 'Show preview').click();
  await expect(notice(page, 'This does not work before yt-dlp is installed')).toBeVisible();
  app.server.api.install('ytdlp');
  await button(page, 'Show preview').click();
  await expect(page.getByText('Checking link')).toBeVisible();
  app.tick();
  await button(page, 'Archive one video').click();
  await expect(page.getByText('It starts as soon as the setup is finished.')).toBeVisible();
});

test.describe('when yt-dlp disappears later', () => {
  test.use({ scenario: 'lost_part' });

  test('every page says so until it is back', async ({ page, app }) => {
    await expect(heading(page)).toHaveText('Overview');
    const lost = notice(page, 'Something the server needs is missing');
    await expect(lost).toBeVisible();
    await expect(page.getByText('Nothing needs your attention.')).toHaveCount(0);
    await app.go('/channels/new');
    await expect(notice(page, 'cannot look up links yet')).toBeVisible();
    await app.go('/add');
    await notice(page, 'cannot look up links yet')
      .getByRole('link', { name: 'Show what is missing' })
      .click();
    await expect(heading(page)).toHaveText('Tools and disk');
    await expect(
      page.getByText('The queue is running, but something it needs is missing now.')
    ).toBeVisible();
    await expect(page.getByText('starts by itself')).toHaveCount(0);
    await expect(page.getByText('This page checks again every 15 seconds.')).toBeVisible();

    app.server.api.install('ytdlp');
    await expect(notice(page, 'Everything is ready')).toBeVisible();
    await app.go('/');
    await expect(heading(page)).toHaveText('Overview');
    await expect(lost).toHaveCount(0);
    await app.go('/add');
    await expect(notice(page, 'cannot look up links yet')).toHaveCount(0);
  });
});

test('keys that cannot be checked are saved, and the page says so', async ({ page, app }) => {
  await app.go('/settings/archive-keys');
  await page.getByLabel('Access key').fill('UNKNOWN00000');
  await page.getByLabel('Secret key', { exact: true }).fill('EXAMPLEsecret001');
  await button(page, 'Check and save').click();
  await expect(notice(page, 'archive.org did not answer the check')).toBeVisible();
});

test('a file that cannot be written leads to the command', async ({ page, app }) => {
  app.server.api.keysNotSaved = {
    status: 500,
    headers: {},
    body: {
      error: {
        code: 'keys_not_saved',
        field: null,
        params: { path: '/var/lib/yt2aorg/ia.ini', command: 'yt2aorg setup --skip-tools' }
      }
    }
  };
  await app.go('/settings/archive-keys');
  await page.getByLabel('Access key').fill('EXAMPLEaccess001');
  await page.getByLabel('Secret key', { exact: true }).fill('EXAMPLEsecret001');
  await button(page, 'Check and save').click();
  await expect(notice(page, 'The server could not write /var/lib/yt2aorg/ia.ini')).toBeVisible();
  await expect(page.getByText('yt2aorg setup --skip-tools')).toBeVisible();
});

test('keys from the environment have no form', async ({ page, app }) => {
  app.server.api.keys = { state: 'unknown', source: 'environment', path: null, command: null };
  await app.go('/settings/archive-keys');
  await expect(page.getByText('IA_ACCESS_KEY_ID')).toBeVisible();
  await expect(page.locator('main form')).toHaveCount(0);
});

test('"Check now" asks the server at once', async ({ page, app }) => {
  await app.go('/setup');
  await button(page, 'Check now').click();
  await expect.poll(() => app.server.log.some(({ url }) => url.endsWith('/setup/check'))).toBe(true);
  await expect(button(page, 'Check now')).toBeVisible();
});

test('a command is copied', async ({ page, app, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  await app.go('/setup');
  await button(page, 'Copy').last().click();
  await expect(button(page, 'Copied.')).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(
    'sudo apt update && sudo apt install -y ffmpeg'
  );
});

test('a browser without clipboard selects the command', async ({ page, app }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', { value: undefined });
  });
  await app.go('/setup');
  await button(page, 'Copy').last().click();
  await expect(page.getByText('Copying did not work.').first()).toBeVisible();
  expect(await page.evaluate(() => String(window.getSelection()))).toBe(
    'sudo apt update && sudo apt install -y ffmpeg'
  );
});

test('several commands for the same part are a choice', async ({ page, app }) => {
  const ffmpeg = app.server.api.items.find((item) => item.id === 'ffmpeg');
  ffmpeg.commands = ['apt update && apt install -y ffmpeg', 'dnf install -y ffmpeg-free'];
  await app.go('/setup');
  await expect(page.getByText('Run one of these commands in a terminal on the server')).toBeVisible();
  await expect(page.getByText('dnf install -y ffmpeg-free')).toBeVisible();
});
