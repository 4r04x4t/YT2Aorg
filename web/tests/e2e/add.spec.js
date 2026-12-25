import { button, expect, heading, link, notice, test } from './fixtures.js';

const video = 'https://www.youtube.com/watch?v=EXAMPLE0009';

/** Looks the links up and waits for what comes next. */
async function check(page, app, text) {
  await page.getByLabel('Links').fill(text);
  await button(page, 'Show preview').click();
  await expect(page.getByText(/Checking link 1 of/)).toBeVisible();
  app.tick(60);
}

test.use({ scenario: 'empty' });
test.beforeEach(({ app }) => app.go('/add'));

test('one video goes into the public collection', async ({ page, app }) => {
  await check(page, app, video);
  await expect(page.getByRole('heading', { name: 'Preview' })).toBeFocused();
  await expect(page.getByText('One video, about 189 MB')).toBeVisible();
  await expect(page.getByRole('radio', { name: 'Public collection' })).toBeChecked();
  await expect(page.getByRole('radio', { name: 'Public collection' })).toHaveAccessibleDescription(
    /opensource_movies, or opensource_audio for SoundCloud/
  );
  await expect(page.getByText('Archived videos are public')).toBeVisible();
  await button(page, 'Archive one video').click();
  await expect(notice(page, 'One job was added to the queue.')).toBeVisible();
  expect(app.server.log.at(-1)?.body).toEqual({ collection: null, streams: 'mux' });
  expect(app.server.api.jobs[0]).toMatchObject({ url: video, state: 'queued' });
  await button(page, 'Add more').click();
  await expect(page.getByLabel('Links')).toHaveValue('');
  await expect(page.getByLabel('Links')).toBeFocused();
});

test('a list shows what was refused and needs a collection', async ({ page, app }) => {
  await check(page, app, `${video}\nhttps://www.youtube.com/watch?v=EXAMPLE0010\nno link\n# a comment`);
  await expect(page.getByText('2 videos, size not known in advance')).toBeVisible();
  await expect(page.getByText(/This stream starts at/)).toBeVisible();
  await expect(page.getByRole('heading', { name: 'One link was not accepted' })).toBeVisible();
  await expect(page.getByText('This is not a link the server can read.')).toBeVisible();
  // The same three as on the command line and in the bot.
  await expect(
    page.getByRole('radio', { name: 'Public collection (opensource_movies)' })
  ).toHaveAccessibleDescription('For videos that are meant to stay.');
  await expect(page.getByRole('radio', { name: 'Your own collection' })).toHaveAccessibleDescription(
    /on request once you have at least 50 items/
  );

  await button(page, 'Archive 2 videos').click();
  await expect(page.getByText('Several videos need a collection. Choose one.')).toBeVisible();
  await expect(page.getByRole('radio', { name: 'Public collection' })).toBeFocused();
  const testCollection = page.getByRole('radio', { name: 'Test collection' });
  await expect(testCollection).toHaveAccessibleDescription(/removes most items in it after 30 days/);
  await testCollection.check();
  await page.getByRole('radio', { name: 'Picture and sound as separate files' }).check();
  await button(page, 'Archive 2 videos').click();
  await expect(notice(page, '2 jobs were added to the queue.')).toBeVisible();
  expect(app.server.log.at(-1)?.body).toEqual({ collection: 'test_collection', streams: 'separate' });
});

test('another collection may be given by its address', async ({ page, app }) => {
  await check(page, app, 'https://www.youtube.com/playlist?list=12');
  await expect(page.getByText('12 videos, size not known in advance')).toBeVisible();
  await expect(page.getByText('and 4 more')).toBeVisible();
  await button(page, 'Show more').click();
  await expect(page.getByText('Village chronicle, part 12')).toBeVisible();
  await page.getByRole('radio', { name: 'Your own collection' }).check();
  const name = page.getByLabel('Name of the collection');
  await name.fill('not possible!');
  await button(page, 'Archive 12 videos').click();
  await expect(name).toBeFocused();
  await expect(name).toHaveAccessibleDescription(/Only letters, digits/);
  await name.fill('https://archive.org/details/village_archive');
  await button(page, 'Archive 12 videos').click();
  await expect(notice(page, '12 jobs were added')).toBeVisible();
  expect(app.server.api.jobs[0].collection).toBe('village_archive');
});

test('the default of the server is selected', async ({ page, app }) => {
  app.server.api.defaultCollection = 'village_archive';
  await check(page, app, 'https://www.youtube.com/playlist?list=3');
  await expect(page.getByRole('radio', { name: 'Default of this server: village_archive' })).toBeChecked();
  await button(page, 'Archive 3 videos').click();
  await expect(notice(page, '3 jobs were added')).toBeVisible();
});

test('nothing usable leads back to the links', async ({ page, app }) => {
  await button(page, 'Show preview').click();
  await expect(page.getByLabel('Links')).toHaveAccessibleDescription(/Paste at least one link/);
  await expect(page.getByLabel('Links')).toBeFocused();
  await check(page, app, 'https://www.youtube.com/watch?v=robot');
  await expect(notice(page, 'None of these links can be archived now.')).toBeFocused();
  await expect(page.getByText('Try this link again in a few hours.')).toBeVisible();
  await expect(page.getByText('the site wants to see a login')).toBeVisible();
  await expect(link(page, 'How to save a login')).toHaveAttribute('href', /web-interface\.md#bot-check$/);
  await expect(page.getByLabel('Links')).toHaveValue(/robot/);
});

test('a preview that is too old is not queued, and the links are still there', async ({ page, app }) => {
  await check(page, app, video);
  await expect(button(page, 'Archive one video')).toBeVisible();
  app.server.api.now = () => Date.now() + 16 * 60_000;
  await button(page, 'Archive one video').click();
  await expect(notice(page, 'This preview has expired')).toBeVisible();
  await expect(page.getByLabel('Links')).toHaveValue(video);
  expect(app.server.api.jobs.some((job) => job.url === video)).toBe(false);
});

test('a double click queues a video once', async ({ page, app }) => {
  await check(page, app, video);
  await button(page, 'Archive one video').dblclick();
  await expect(notice(page, 'One job was added to the queue.')).toBeVisible();
  expect(app.server.log.filter(({ url }) => url.endsWith('/archive'))).toHaveLength(1);
});

test('a preview goes on while another page is open', async ({ page, app }) => {
  await page.getByLabel('Links').fill(`${video}\nhttps://www.youtube.com/watch?v=EXAMPLE0010`);
  await button(page, 'Show preview').click();
  await expect(page.getByText('Checking link 1 of 2')).toBeVisible();
  app.tick();
  await expect(page.getByText('Checking link 2 of 2')).toBeVisible();
  await link(page, 'Channels').first().click();
  await expect(heading(page)).toHaveText('Channels');
  app.tick();
  await link(page, 'Add').first().click();
  await expect(page.getByRole('heading', { name: 'Preview' })).toBeVisible();
  await button(page, 'Discard').click();
  await expect(page.getByLabel('Links')).toHaveValue(/EXAMPLE0010/);
  await expect.poll(() => app.server.api.previews.size).toBe(0);
});

test('a page that is loaded again shows its preview again', async ({ page, app }) => {
  // The phone throws tabs away, and a computer reloads them. Six times used to lock the page.
  for (let i = 0; i < 6; i++) {
    await check(page, app, video);
    await expect(page.getByRole('heading', { name: 'Preview' })).toBeVisible();
    await page.reload();
    await expect(page.getByRole('heading', { name: 'Preview' })).toBeVisible();
    await expect(page.getByText('One video, about 189 MB')).toBeVisible();
    await button(page, 'Discard').click();
    await expect(page.getByLabel('Links')).toHaveValue(video);
  }
  await expect.poll(() => app.server.api.previews.size).toBe(0);

  // Links that were only typed are kept, too, and a preview that has ended meanwhile leaves them.
  await page.reload();
  await expect(page.getByLabel('Links')).toHaveValue(video);
  await check(page, app, video);
  await expect(page.getByRole('heading', { name: 'Preview' })).toBeVisible();
  app.server.api.previews.clear();
  await page.reload();
  await expect(page.getByLabel('Links')).toHaveValue(video);

  await check(page, app, video);
  await button(page, 'Archive one video').click();
  await expect(notice(page, 'One job was added to the queue.')).toBeVisible();
  await page.reload();
  await expect(page.getByLabel('Links')).toHaveValue('');
  expect(await page.evaluate(() => ({ ...sessionStorage }))).toEqual({});
});

test('nothing that was typed is left after a logout', async ({ page, app }) => {
  await page.getByLabel('Links').fill(video);
  await app.go('/settings');
  expect(await page.evaluate(() => JSON.stringify({ ...sessionStorage }))).toContain(video);
  await button(page.locator('main'), 'Log out').click();
  await expect(heading(page)).toHaveText('Log in');
  expect(await page.evaluate(() => ({ ...sessionStorage }))).toEqual({});
});

test('previews of tabs that were closed make room for a new one', async ({ page, app }) => {
  for (let i = 0; i < 7; i++) {
    await check(page, app, video);
    await expect(page.getByRole('heading', { name: 'Preview' })).toBeVisible();
    await page.evaluate(() => sessionStorage.clear());
    await page.reload();
    await expect(page.getByLabel('Links')).toBeVisible();
  }
  expect(app.server.api.previews.size).toBe(5);
});

test('a lookup can be stopped', async ({ page, app }) => {
  await page.getByLabel('Links').fill(video);
  await button(page, 'Show preview').click();
  await button(page, 'Stop').click();
  await expect(page.getByLabel('Links')).toHaveValue(video);
  await expect.poll(() => app.server.api.previews.size).toBe(0);
});

test('a file fills the field', async ({ page }) => {
  const file = page.getByLabel(/Or choose a text file/);
  await file.setInputFiles({ name: 'links.pdf', mimeType: 'application/pdf', buffer: Buffer.from('x') });
  await expect(page.getByText('Only .txt files work here.')).toBeVisible();
  await file.setInputFiles({ name: 'big.txt', mimeType: 'text/plain', buffer: Buffer.alloc(1_100_000, 'x') });
  await expect(page.getByText('The file is too large.')).toBeVisible();
  await file.setInputFiles({
    name: 'links.txt',
    mimeType: 'text/plain',
    buffer: Buffer.from(`\uFEFF${video}\r\n`)
  });
  await expect(page.getByLabel('Links')).toHaveValue(video);
  await expect(page.getByText('The file is too large.')).toHaveCount(0);
});

test.describe('with jobs in the queue', () => {
  test.use({ scenario: 'busy' });

  test('a link with a job keeps that job', async ({ page, app }) => {
    await check(page, app, 'https://www.youtube.com/watch?v=EXAMPLE0005');
    await button(page, 'Archive one video').click();
    await expect(page.getByText('One link already had an unfinished job.')).toBeVisible();
    await expect(link(page, 'Unfinished rehearsal')).toBeVisible();
  });

  test('a full queue keeps the preview', async ({ page, app }) => {
    app.server.api.queueLimit = 1;
    await check(page, app, video);
    await button(page, 'Archive one video').click();
    await expect(notice(page, 'At most 1 unfinished jobs are possible')).toBeFocused();
    app.server.api.queueLimit = 100;
    await button(page, 'Archive one video').click();
    await expect(notice(page, 'One job was added to the queue.')).toBeVisible();
  });
});

test('what archive.org has already needs nothing', async ({ page, app }) => {
  await check(page, app, 'https://www.youtube.com/watch?v=stored');
  await expect(notice(page, 'This video is already on archive.org')).toBeFocused();
  await expect(link(page, /Open on archive.org/)).toHaveAttribute(
    'href',
    'https://archive.org/details/youtube-stored'
  );
  await expect(button(page, /^Archive/)).toHaveCount(0);
  await button(page, 'Add more').click();

  await check(page, app, `https://www.youtube.com/watch?v=stored\n${video}`);
  await expect(page.getByText('One of the 2 videos is already on archive.org and is skipped.')).toBeVisible();
  await page.getByRole('radio', { name: 'Public collection' }).check();
  await button(page, 'Archive one video').click();
  await expect(page.getByText('One video was skipped because it is already on archive.org.')).toBeVisible();
  expect(app.server.log.at(-1)?.body).toEqual({ collection: 'opensource_movies', streams: 'mux' });
});

test('a video behind a login waits for it, and a cut off one names its job', async ({ page, app }) => {
  await check(page, app, 'https://www.youtube.com/watch?v=login\nhttps://www.youtube.com/watch?v=halfway');
  await expect(page.getByText(/^This video is age-restricted. The job waits until/)).toBeVisible();
  await expect(link(page, 'Open the job')).toHaveAttribute('href', /^\/jobs\//);
});

test('comments and chat can be chosen for these videos', async ({ page, app }) => {
  await check(page, app, video);
  await expect(page.getByLabel('Comments')).toHaveValue('top');
  await expect(page.getByLabel('Comments')).toHaveAccessibleDescription(
    'At most 500 per video; the page announces about 1,840.'
  );
  await expect(page.getByText('There is no chat with this video.')).toBeVisible();
  await page.getByLabel('Comments').selectOption({ label: 'save all' });
  await expect(page.getByLabel('Comments')).toHaveAccessibleDescription(/^At most 5,000 per video/);
  await button(page, 'Archive one video').click();
  await expect(notice(page, 'One job was added to the queue.')).toBeVisible();
  // The chat was not touched, so the setting of the server counts.
  expect(app.server.log.at(-1)?.body).toEqual({ collection: null, streams: 'mux', comments: 'all' });
});

test('nothing is claimed about the pages of several videos', async ({ page, app }) => {
  await check(page, app, 'https://www.youtube.com/playlist?list=3');
  await expect(page.getByLabel('Comments')).toHaveAccessibleDescription('At most 500 per video.');
  await expect(page.getByLabel('Chat of streams')).toHaveValue('messages');
  await page.getByLabel('Chat of streams').selectOption({ label: 'save the messages and profile pictures' });
  await page.getByLabel('Comments').selectOption({ label: 'do not save' });
  await expect(page.getByLabel('Comments')).toHaveAccessibleDescription('');
  await page.getByRole('radio', { name: 'Test collection' }).check();
  await button(page, 'Archive 3 videos').click();
  await expect(notice(page, '3 jobs were added')).toBeVisible();
  expect(app.server.log.at(-1)?.body).toMatchObject({ comments: 'off', chat: 'messages+avatars' });
});

test('broadcasts of Twitch are deleted there, and a paused site is named', async ({ page, app }) => {
  app.server.api.sites = [{ site: 'twitch.tv', until: '2026-12-23T14:00:00Z' }];
  await check(page, app, 'https://www.twitch.tv/videos/1000004');
  await expect(page.getByText(/^Twitch deletes past broadcasts by itself./)).toBeVisible();
  await expect(page.getByText(/the job waits for the end and then archives all of it/)).toBeVisible();
  await expect(page.getByText('Twitch has no comments under its videos.')).toBeVisible();
  const careful = page.getByText(/After that, the video exists nowhere/);
  await expect(careful).toHaveCount(0);
  await page.getByRole('radio', { name: 'Test collection' }).check();
  await expect(careful).toBeVisible();
  await button(page, 'Archive one video').click();
  await expect(page.getByText('One stream is still running. Its job waits for the end.')).toBeVisible();
  await expect(page.getByText(/^twitch.tv asked for a bot check/)).toBeVisible();
});

test('a channel that is too large comes with the command for it', async ({ page, app }) => {
  await check(page, app, 'https://www.youtube.com/@toomany-some');
  await expect(page.getByText(/leads to 812 videos. 300 of them are already on archive.org/)).toBeVisible();
  await expect(page.locator('main code')).toContainText(
    "yt2aorg jobs add --collection opensource_movies 'https://"
  );
});

test('while a site is paused, a video can be added and a channel cannot', async ({ page, app }) => {
  await check(page, app, 'https://www.youtube.com/watch?v=paused00001');
  await expect(notice(page, /youtube\.com asked for a bot check.*start by themselves/)).toBeVisible();
  await button(page, 'Archive one video').click();
  await expect(notice(page, 'One job was added to the queue.')).toBeVisible();

  await button(page, 'Add more').click();
  await check(page, app, 'https://www.youtube.com/playlist?pausedlist');
  await expect(
    page.getByText(/leaves it alone until .*, so a channel or list cannot be read now/)
  ).toBeVisible();
});
