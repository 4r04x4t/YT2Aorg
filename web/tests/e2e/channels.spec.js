import { button, expect, heading, link, notice, test } from './fixtures.js';

const collection = (page) => page.getByLabel('Collection on archive.org');

test('a channel is added', async ({ page, app }) => {
  await app.go('/channels');
  await expect(page.locator('main ul.panel > li')).toHaveCount(2);
  await link(page, 'Add a channel').click();
  await expect(heading(page)).toBeFocused();
  await button(page, 'Watch this channel').click();
  await expect(page.getByLabel('Link of the channel or playlist')).toBeFocused();
  await expect(collection(page)).toHaveAccessibleDescription(/Enter the name of a collection/);

  await page.getByLabel('Link of the channel or playlist').fill('https://www.youtube.com/@example');
  await collection(page).fill('test_collection');
  await page.getByRole('checkbox', { name: 'Shorts' }).uncheck();
  await page.getByText('More settings', { exact: true }).click();
  await page.getByLabel('Check for new videos').selectOption({ label: 'every hour' });
  await page.getByLabel('Videos per day at most').fill('5');
  await page.getByLabel('Data per day at most (GB)').fill('2,5');
  await button(page, 'Watch this channel').click();
  await expect(page.getByText('Looking up the channel…').first()).toBeVisible();
  await expect(collection(page)).toBeDisabled();
  expect(app.server.log.findLast(({ method }) => method === 'POST')?.body).toEqual({
    url: 'https://www.youtube.com/@example',
    collection: 'test_collection',
    auto: true,
    sections: ['videos', 'streams'],
    interval_seconds: 3600,
    cron: null,
    quiet_from: null,
    quiet_to: null,
    delay_seconds: 0,
    daily_videos: 5,
    daily_bytes: 2_500_000_000,
    backfill: false,
    chat: '',
    comments: ''
  });
  app.tick(3);
  await expect(notice(page, 'The channel is watched now.')).toBeVisible();
  await expect(page).toHaveURL(/\/channels\/UCExample3/);
  await expect(page.getByText('Nothing was found yet.')).toBeVisible();

  // After the first check it would be wrong to announce the first check.
  const added = app.server.api.channels.find(({ id }) => page.url().endsWith(id));
  added.last_checked_at = added.created_at;
  app.server.api.videos = [];
  app.server.api.emit('refresh', { topics: ['channels'] });
  await expect(page.getByText('The last check found nothing new.')).toBeVisible();
});

test('a lookup goes on while the page is left', async ({ page, app }) => {
  await app.go('/channels/new');
  await page.getByLabel('Link of the channel or playlist').fill('https://www.youtube.com/@example');
  await collection(page).fill('test_collection');
  await button(page, 'Watch this channel').click();
  await expect(page.getByRole('progressbar')).toBeVisible();
  await link(page, 'Overview').first().click();
  await expect(heading(page)).toHaveText('Overview');
  app.tick(3);
  await link(page, 'Channels').first().click();
  await expect(page.locator('main ul.panel > li')).toHaveCount(3);
});

test('a channel that is watched already is not changed', async ({ page, app }) => {
  const [first] = app.server.api.channels;
  Object.defineProperty(first, 'handle', { value: 'https://www.youtube.com/@known' });
  await app.go('/channels/new');
  const address = page.getByLabel('Link of the channel or playlist');
  await address.fill('https://www.youtube.com/@known');
  await collection(page).fill('test_collection');
  await button(page, 'Watch this channel').click();
  await expect(page.getByRole('progressbar')).toBeVisible();
  app.tick(3);
  await expect(notice(page, 'This channel is already watched')).toBeFocused();
  await expect(link(page, 'Open its settings')).toHaveAttribute('href', `/channels/${first.id}`);

  await address.fill('https://www.youtube.com/@someone');
  await button(page, 'Watch this channel').click();
  await expect(page.getByRole('progressbar')).toBeVisible();
  app.tick(3);
  await expect(notice(page, 'This channel is already watched')).toBeVisible();
  await expect(link(page, 'Open its settings')).toHaveCount(0);
});

test('a lookup that fails keeps the form', async ({ page, app }) => {
  await app.go('/channels/new');
  const address = page.getByLabel('Link of the channel or playlist');
  await address.fill('https://www.youtube.com/@robot');
  await collection(page).fill('test_collection');
  await button(page, 'Watch this channel').click();
  await expect(page.getByRole('progressbar')).toBeVisible();
  app.tick(3);
  await expect(notice(page, 'The site asked for a bot check')).toBeFocused();
  await expect(link(page, 'How to save a login')).toBeVisible();
  await expect(address).toHaveValue('https://www.youtube.com/@robot');
  await expect(address).toBeEnabled();

  // The address itself is wrong: the reason stands at the field, and the focus goes there.
  await address.fill('https://www.youtube.com/@unknown');
  await button(page, 'Watch this channel').click();
  await expect(page.getByRole('progressbar')).toBeVisible();
  app.tick(3);
  await expect(address).toBeFocused();
  await expect(address).toHaveAccessibleDescription(/could not find out which channel this is/);
});

test('an error of the server stands next to its field', async ({ page, app }) => {
  await app.go('/channels/new');
  await page.getByLabel('Link of the channel or playlist').fill('https://www.youtube.com/@example');
  await collection(page).fill('test_collection');
  await page.getByText('More settings', { exact: true }).click();
  await page.getByLabel('Check for new videos').selectOption('cron');
  await expect(page.getByText('in the time zone of the server (Europe/Budapest)')).toBeVisible();
  await page.getByLabel('Cron schedule').fill('at six in the morning');
  await page.getByText('More settings', { exact: true }).click();
  await button(page, 'Watch this channel').click();
  // The closed part of the form opens, so that the wrong field can be seen.
  await expect(page.getByLabel('Cron schedule')).toBeFocused();
  await expect(page.getByLabel('Cron schedule')).toHaveAccessibleDescription(/not a valid cron schedule/);
});

test('a channel is changed, paused, resumed and removed', async ({ page, app }) => {
  const [first] = app.server.api.channels;
  await app.go('/channels');
  await link(page, first.id).click();
  await expect(page.getByText('2 videos are waiting')).toBeVisible();
  await expect(page.getByText('Members only, not archived')).toBeVisible();

  await collection(page).fill('village_archive');
  await button(page, 'Save').click();
  await expect(notice(page, 'The settings are saved')).toBeFocused();
  const patch = app.server.log.findLast(({ method }) => method === 'PATCH');
  expect(patch?.body).toEqual({ collection: 'village_archive' });

  await button(page, 'Pause').click();
  await expect(notice(page, 'The channel is paused.')).toBeVisible();
  await expect(page.getByText('Paused', { exact: true })).toBeVisible();
  await button(page, 'Resume').click();
  await expect(notice(page, 'The channel is checked again.')).toBeVisible();

  await button(page, 'Remove').click();
  await page.getByRole('dialog').getByRole('button', { name: 'Keep it' }).click();
  expect(app.server.api.channels).toHaveLength(2);
  await button(page, 'Remove').click();
  await page.getByRole('dialog').getByRole('button', { name: 'Remove the channel' }).click();
  await expect(heading(page)).toHaveText('Channels');
  await expect(notice(page, 'The channel is no longer watched.')).toBeVisible();
  await expect(page.locator('main ul.panel > li')).toHaveCount(1);
});

test('channels are told apart by their names', async ({ page, app }) => {
  const [named, unnamed] = app.server.api.channels;
  await app.go('/channels');
  const rows = page.locator('main ul.panel > li');
  await expect(rows.first()).toContainText('Village chronicle');
  await expect(rows.first()).toContainText(named.id);
  await expect(rows.last().locator('.title')).toHaveText(`youtube.com/channel/${unnamed.id}`);
  await link(page, 'Village chronicle').click();
  await expect(heading(page)).toHaveText('Village chronicle');
  await expect(page).toHaveTitle('Village chronicle – YT2Aorg');
  await expect(page.getByText(`youtube.com/channel/${named.id}`)).toBeVisible();
  // The first look at the feed tells the name of a channel that was added by its address.
  await app.go(`/channels/${unnamed.id}`);
  await expect(heading(page)).toHaveText(`youtube.com/channel/${unnamed.id}`);
  unnamed.name = 'Harbour webcam';
  app.server.api.emit('refresh', { topics: ['channels'] });
  await expect(heading(page)).toHaveText('Harbour webcam');
});

test('a form that is open does not undo what somebody else changes', async ({ page, app }) => {
  const [first] = app.server.api.channels;
  await app.go(`/channels/${first.id}`);
  const backfill = page.getByRole('checkbox', { name: 'Also archive the older videos' });
  await expect(collection(page)).toHaveValue('test_collection');
  const elsewhere = (change) => {
    Object.assign(first, change);
    app.server.api.emit('refresh', { topics: ['channels'] });
  };
  elsewhere({ collection: 'collection_b' });
  await expect(collection(page)).toHaveValue('collection_b');

  // The limit is worth setting now, so the part of the form with it opens.
  const limit = page.getByLabel('Videos per day at most');
  await expect(limit).toBeHidden();
  await backfill.check();
  await expect(limit).toBeVisible();
  elsewhere({ collection: 'collection_c' });
  await expect(collection(page)).toHaveValue('collection_c');
  await expect(backfill).toBeChecked();
  await button(page, 'Save').click();
  await expect(notice(page, 'The settings are saved')).toBeVisible();
  expect(app.server.log.findLast(({ method }) => method === 'PATCH')?.body).toEqual({ backfill: true });
  expect(first.collection).toBe('collection_c');
});

test('comments and chat follow the server until somebody chooses', async ({ page, app }) => {
  const [first] = app.server.api.channels;
  first.chat = '';
  await app.go(`/channels/${first.id}`);
  const comments = page.getByLabel('Comments');
  await expect(comments).toHaveValue('');
  await expect(comments.locator('option:checked')).toHaveText('server default: save the most relevant ones');
  await expect(comments).toHaveAccessibleDescription('At most 500 per video.');
  await expect(page.getByLabel('Chat of streams').locator('option:checked')).toHaveText(
    'server default: save the messages'
  );
  await comments.selectOption({ label: 'save all' });
  await expect(comments).toHaveAccessibleDescription('At most 5,000 per video.');
  await button(page, 'Save').click();
  await expect(notice(page, 'The settings are saved')).toBeVisible();
  expect(app.server.log.findLast(({ method }) => method === 'PATCH')?.body).toEqual({ comments: 'all' });
  await expect(comments).toHaveValue('all');
});

test('a channel of Twitch has its own sections and words', async ({ page, app }) => {
  await app.go('/channels/new');
  await page.getByLabel('Link of the channel or playlist').fill('https://www.twitch.tv/examplestreamer');
  await expect(page.getByRole('checkbox', { name: 'Past broadcasts and streams' })).toBeChecked();
  await expect(page.getByRole('checkbox', { name: 'Clips' })).not.toBeChecked();
  await expect(page.getByRole('checkbox', { name: 'Shorts' })).toHaveCount(0);
  await expect(page.getByText('Twitch has no comments under its videos.')).toBeVisible();
  await expect(
    page.getByLabel('Chat of streams').getByRole('option', { name: 'the pictures of the emotes' })
  ).toHaveCount(1);
  const careful = page.getByText(/After that, the video exists nowhere/);
  await expect(careful).toHaveCount(0);
  await collection(page).fill('test_collection');
  await expect(careful).toBeVisible();
  await collection(page).fill('opensource_movies');
  await expect(careful).toHaveCount(0);
});

test.describe('a channel of Twitch in trouble', () => {
  test.use({ scenario: 'attention' });

  test('says what Twitch deletes and what is not archived', async ({ page, app }) => {
    const [channel] = app.server.api.channels;
    for (const path of ['/channels', `/channels/${channel.id}`]) {
      await app.go(path);
      await expect(page.getByText('2 videos are waiting')).toBeVisible();
      await expect(page.getByText('One stream is planned or running')).toBeVisible();
      await expect(page.getByText(/^One video is larger than the daily limit of this channel/)).toBeVisible();
      await expect(
        page.getByText(/^Twitch did not answer. 4 checks in a row have failed since/)
      ).toBeVisible();
      await expect(page.getByText(/^Twitch deletes the oldest broadcast between about/)).toBeVisible();
    }
    await expect(page.getByText(/not recorded once the videos of the day are used up/)).toBeVisible();
    await expect(page.getByText(/After that, the video exists nowhere/).first()).toBeVisible();
    await expect(page.getByRole('checkbox', { name: 'Highlights' })).toBeVisible();
  });
});

test('a channel that does not exist', async ({ page, app }) => {
  await app.go('/channels/nothing');
  await expect(heading(page)).toHaveText('This channel is not watched');
});
