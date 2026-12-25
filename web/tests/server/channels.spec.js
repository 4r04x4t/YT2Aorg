import { accessible, button, expect, heading, link, notice, picture, ready, test } from './fixtures.js';

const id = 'UCExample0Channel0000000';

// The server refuses the cron schedule that the test enters.
test.use({ provoked: /^\/api\/v1\/channel-requests 422$/ });

test('a channel is watched, and its new video is archived by itself', async ({ page, world }) => {
  world.publish('EXAMPLE0001', { title: 'An old video' });
  world.publish('EXAMPLE0002', { title: 'A new video' });
  world.openChannel(id, '@example', ['EXAMPLE0001']);
  await ready(page, world);
  await link(page, 'Channels').first().click();
  await expect(page.getByText('No channel is watched yet')).toBeVisible();
  await picture(page, 'channels-empty');
  await link(page, 'Add a channel').first().click();

  await test.step('the form names what is wrong', async () => {
    await button(page, 'Watch this channel').click();
    await expect(page.getByLabel('Link of the channel or playlist')).toBeFocused();
    await page.getByLabel('Link of the channel or playlist').fill('https://www.youtube.com/@example');
    await page.getByLabel('Collection on archive.org').fill('test_collection');
    await page.getByText('More settings', { exact: true }).click();
    await page.getByLabel('Check for new videos').selectOption({ label: 'by a cron schedule' });
    await page.getByLabel('Cron schedule').fill('at six in the morning');
    await button(page, 'Watch this channel').click();
    await expect(page.getByLabel('Cron schedule')).toHaveAccessibleDescription(/not a valid cron schedule/);
    await picture(page, 'channel-new-errors');
    await accessible(page);
  });

  // New videos are those that the feed names after the channel was added.
  world.outside.feeds.set(id, [
    { id: 'EXAMPLE0002', title: 'A new video', published: new Date(Date.now() + 5000).toISOString() }
  ]);
  await page.getByLabel('Check for new videos').selectOption({ label: 'every 15 minutes' });
  await button(page, 'Watch this channel').click();
  await expect(notice(page, 'The channel is watched now.')).toBeVisible();
  await expect(page).toHaveURL(`${world.address}/channels/${id}`);
  await expect(heading(page)).toHaveText('Example channel');
  await expect(link(page, 'A new video')).toBeVisible({ timeout: 60_000 });
  await expect(page.getByText('Archived', { exact: true })).toBeVisible({ timeout: 90_000 });
  await picture(page, 'channel');
  await accessible(page);
  await expect.poll(() => world.outside.items.has('youtube-EXAMPLE0002')).toBe(true);
  expect(world.outside.items.get('youtube-EXAMPLE0002')?.metadata.collection).toBe('test_collection');
  expect(world.outside.items.has('youtube-EXAMPLE0001')).toBe(false);

  await test.step('pause, resume, change and remove', async () => {
    await button(page, 'Pause').click();
    await expect(notice(page, 'The channel is paused.')).toBeVisible();
    await button(page, 'Resume').click();
    await expect(notice(page, 'The channel is checked again.')).toBeVisible();
    await page.getByLabel('Collection on archive.org').fill('village_archive');
    await page.getByText('More settings', { exact: true }).click();
    await page.getByLabel('Videos per day at most').fill('5');
    await button(page, 'Save').click();
    await expect(notice(page, 'The settings are saved')).toBeVisible();
    await page.reload();
    await expect(page.getByLabel('Collection on archive.org')).toHaveValue('village_archive');
    await expect(page.getByLabel('Videos per day at most')).toHaveValue('5');
    const { text } = await world.command('channels', 'list');
    expect(text).toContain('village_archive');

    await link(page, 'Channels').first().click();
    await expect(link(page, 'Example channel')).toContainText(id);
    await picture(page, 'channels');
    await link(page, id).click();
    await button(page, 'Remove').click();
    await page.getByRole('dialog').getByRole('button', { name: 'Remove the channel' }).click();
    await expect(heading(page)).toHaveText('Channels');
    await expect(page.getByText('No channel is watched yet')).toBeVisible();
  });
});

test('a form that is open does not undo a change in a terminal', async ({ page, world }) => {
  world.outside.channelName = 'Harbour webcam';
  world.outside.feeds.set(id, [
    { id: 'EXAMPLE0002', title: 'A video', published: new Date(Date.now() - 86_400_000).toISOString() }
  ]);
  world.publish('EXAMPLE0002', { title: 'A video' });
  await ready(page, world);
  const address = `https://www.youtube.com/channel/${id}`;
  await world.command('channels', 'add', address, '--collection', 'collection_a');
  await page.goto(`${world.address}/channels/${id}`);
  // Nobody was asked for the name of this channel; its feed tells it at the first check.
  await expect(heading(page)).toHaveText('Harbour webcam', { timeout: 60_000 });
  const collection = page.getByLabel('Collection on archive.org');
  await expect(collection).toHaveValue('collection_a');
  const changed = await world.command('channels', 'set', id, '--collection', 'collection_b');
  expect(changed.code, changed.text).toBe(0);
  await page.getByRole('checkbox', { name: 'Also archive the older videos' }).check();
  await button(page, 'Save').click();
  await expect(notice(page, 'The settings are saved')).toBeVisible();
  await expect(collection).toHaveValue('collection_b');
  await expect(page.getByRole('checkbox', { name: 'Also archive the older videos' })).toBeChecked();
  await expect(heading(page)).toHaveText('Harbour webcam');
});

test('a channel that cannot be found or is watched already', async ({ page, world }) => {
  world.publish('EXAMPLE0001', { title: 'An old video' });
  world.openChannel(id, '@example', ['EXAMPLE0001']);
  await ready(page, world);
  await world.command(
    'channels',
    'add',
    'https://www.youtube.com/@example',
    '--collection',
    'test_collection'
  );
  await page.goto(`${world.address}/channels/new`);
  const address = page.getByLabel('Link of the channel or playlist');
  await address.fill('https://www.youtube.com/@nobody');
  await page.getByLabel('Collection on archive.org').fill('test_collection');
  await button(page, 'Watch this channel').click();
  await expect(address).toBeFocused();
  await expect(address).toHaveAccessibleDescription(/could not find out which channel this is/);
  await expect(address).toHaveValue('https://www.youtube.com/@nobody');
  await address.fill('https://www.youtube.com/@example');
  await button(page, 'Watch this channel').click();
  await expect(notice(page, 'This channel is already watched')).toBeVisible();
  await expect(link(page, 'Open its settings')).toHaveAttribute('href', `/channels/${id}`);
});
