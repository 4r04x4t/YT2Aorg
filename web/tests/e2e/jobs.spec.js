import { jobId, problemKeys } from '../../fake/data.js';
import { button, expect, heading, jobWith, link, notice, test } from './fixtures.js';

const texts = await import('../../fake/fixtures.js').then(({ readTexts }) => readTexts());

test('the overview answers what works, what runs and what to do', async ({ page, app }) => {
  await app.go('/');
  await expect(page.getByText('Queue: working')).toBeVisible();
  await expect(notice(page, 'One job has stopped and needs you')).toBeVisible();
  await expect(notice(page, 'The data cap is almost used up')).toBeVisible();
  const running = page.locator('section', { has: page.getByRole('heading', { name: 'Running now' }) });
  await expect(running.getByRole('listitem')).toHaveCount(3);
  await expect(running.getByRole('progressbar', { name: 'Downloading' })).toHaveAttribute(
    'value',
    '157286400'
  );
  await expect(link(page, '3 more jobs are waiting.')).toBeVisible();
  await expect(page.getByText('21.5 GB')).toBeVisible();
  await link(page, 'Show the details').click();
  await expect(heading(page)).toHaveText('Queue and history');
  await expect(page.locator('main nav a[aria-current=page]')).toContainText('Needs attention');
});

test('progress arrives without loading the page', async ({ page, app }) => {
  await app.go(`/jobs/${jobId(0)}`);
  await expect(page.getByText('38%')).toBeVisible();
  await expect(page.getByText('157 MB of 419 MB')).toBeVisible();
  await expect(page.locator('li[aria-current=step]')).toHaveText('Download');
  app.tick();
  await expect(page.getByText('181 MB of 419 MB')).toBeVisible();
  app.tick(11);
  await expect(page.locator('li[aria-current=step]')).toHaveText('Upload');
  await expect(page.getByRole('status')).toHaveText('Uploading');
  app.tick(40);
  await expect(link(page, 'Open on archive.org')).toBeVisible();
  await expect(page.getByText('archive.org may need some minutes')).toBeVisible();
});

test('a recording shows its parts', async ({ page, app }) => {
  await app.go(`/jobs/${jobId(2)}`);
  await expect(page.getByText('Recording live')).toBeVisible();
  await expect(page.getByText('3 parts of the recording are uploaded.')).toBeVisible();
  await expect(page.getByRole('progressbar')).not.toHaveAttribute('value');
});

test('stopping a recording says what is lost and what stays', async ({ page, app }) => {
  await app.go(`/jobs/${jobId(2)}`);
  await button(page, 'Cancel the job').click();
  const dialog = page.getByRole('dialog', { name: 'Cancel this job?' });
  await expect(dialog).toContainText('what is missed cannot be recorded later');
  await expect(dialog).toContainText('stays on the server until you press "Try again"');
  await dialog.getByRole('button', { name: 'Cancel the job' }).click();
  await expect(notice(page, /The recording was stopped.*stays public.*still on the server/)).toBeVisible();
});

test('a job is cancelled only after a question', async ({ page, app }) => {
  await app.go(`/jobs/${jobId(0)}`);
  await button(page, 'Cancel the job').click();
  const dialog = page.getByRole('dialog', { name: 'Cancel this job?' });
  await expect(dialog.getByRole('button', { name: 'Keep it' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await expect(button(page, 'Cancel the job')).toBeFocused();
  await button(page, 'Cancel the job').click();
  await dialog.getByRole('button', { name: 'Cancel the job' }).click();
  await expect(notice(page, 'The job is cancelled.')).toBeFocused();
  expect(app.server.api.jobs.find((job) => job.id === jobId(0)).state).toBe('cancelled');
  await button(page, 'Try again').click();
  await expect(notice(page, 'The job is in the queue again.')).toBeVisible();

  // When the job has ended, that is no longer true.
  const job = app.server.api.jobs.find(({ id }) => id === jobId(0));
  app.server.api.changed(Object.assign(job, { state: 'done' }));
  await expect(page.getByText('Archived', { exact: true }).first()).toBeVisible();
  await expect(notice(page, 'The job is in the queue again.')).toBeHidden();
});

test('a job that was replaced says so', async ({ page, app }) => {
  const [first] = app.server.api.jobs.filter((job) => job.state === 'blocked');
  app.server.api.jobs.push({ ...first, id: '1'.repeat(32), state: 'queued' });
  await app.go(`/jobs/${first.id}`);
  await button(page, 'Try again').click();
  await expect(notice(page, 'There is already another unfinished job')).toBeVisible();
});

test('a job that does not exist', async ({ page, app }) => {
  await app.go(`/jobs/${'0'.repeat(32)}`);
  await expect(heading(page)).toHaveText('This job does not exist');
});

test('tabs, search and results', async ({ page, app }) => {
  await app.go('/jobs');
  await expect(link(page, 'Harbour at dawn')).toBeVisible();
  await link(page, 'History').click();
  await expect(link(page, 'Winter market')).toBeVisible();
  await expect(page.getByText('Finished jobs are removed from this list after 30 days.')).toBeVisible();
  await page.getByLabel('Result').selectOption({ label: 'Skipped' });
  await expect(link(page, 'Winter market')).toHaveCount(0);
  await expect(link(page, 'Market opening')).toBeVisible();
  await expect(page).toHaveURL(/state=skipped/);
  await page.getByLabel('Search by link or job ID').fill('nothing');
  await expect(page.getByText('No job matches your search.')).toBeVisible();
  await button(page, 'Clear the search').click();
  await expect(link(page, 'Market opening')).toBeVisible();
  await expect(page.getByLabel('Search by link or job ID')).toHaveValue('');
});

test('a new job waits until it is asked for', async ({ page, app }) => {
  // The queue shows what comes next, so a new job goes to its end; elsewhere the newest is at the top.
  await app.go('/jobs?view=attention');
  const rows = page.locator('main ul.panel > li');
  await expect(rows).toHaveCount(1);
  const first = app.server.api.jobs.find((job) => job.state === 'blocked');
  const added = {
    ...first,
    id: '2'.repeat(32),
    title: 'Brand new',
    url: 'https://www.youtube.com/watch?v=NEW'
  };
  app.server.api.jobs.unshift(added);
  app.server.api.emit('job', added);
  await button(page, 'One new job. Show it').click();
  await expect(rows.first()).toContainText('Brand new');
});

test.describe('many jobs', () => {
  test.use({ scenario: 'large' });

  test('come in portions, and the way back leads to the same place', async ({ page, app }) => {
    await app.go('/jobs');
    const rows = page.locator('main ul.panel > li');
    await expect(rows).toHaveCount(50);
    await button(page, 'Show more').click();
    await expect(rows).toHaveCount(100);
    await rows.nth(80).scrollIntoViewIfNeeded();
    const before = await page.evaluate(() => window.scrollY);
    await rows.nth(80).getByRole('link').click();
    await expect(heading(page)).toBeFocused();
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
    await page.goBack();
    await expect(rows).toHaveCount(100);
    await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(before - 200);
  });
});

test.describe('stopped jobs', () => {
  test.use({ scenario: 'attention' });

  test('every problem says why and what to do', async ({ page, app }) => {
    test.setTimeout(180_000);
    for (const key of problemKeys()) {
      const job = jobWith(app.server, key);
      if (['skipped', 'done'].includes(job.state)) continue; // see the next tests
      await app.go(`/jobs/${job.id}`);
      const box = page.locator('.notice');
      await expect(box).toContainText(texts[`web.problem.${key}.reason`]);
      await expect(box).toContainText(`Next step: ${texts[`web.problem.${key}.step`]}`);
      if (job.problem.command) await expect(box).toContainText(job.problem.command);
      if (job.item_url) await expect(link(box, 'Item on archive.org')).toHaveAttribute('href', job.item_url);
      await expect(button(page, 'Try again')).toBeVisible();
      await expect(button(page, 'Give up on it')).toBeVisible();
      await expect(page.getByText('Technical details', { exact: true })).toBeVisible();
    }
  });

  test('a paused job names the time', async ({ page, app }) => {
    await app.go(`/jobs/${jobId(60)}`);
    await expect(page.getByText(/The server tries again by itself at \d+:\d\d\./)).toBeVisible();
    await expect(
      page.getByText('the site wants to see a login; the guide shows how to save one')
    ).toBeVisible();
    await expect(button(page, 'Try again')).toHaveCount(0);
    await expect(link(page, 'How to save a login')).toBeVisible();
  });

  test('a site that is left alone after a bot check can be used again', async ({ page, app }) => {
    await app.go('/');
    const pause = notice(page, 'youtube.com asked for a bot check');
    await expect(pause).toContainText(/leaves the site alone until .* and then goes on by itself/);
    await button(pause, 'Try now').click();
    await expect(pause).toHaveCount(0);
    const { body } = app.server.log.findLast(({ url }) => url.endsWith('/sites/resume'));
    expect(body).toEqual({ site: 'youtube.com' });
    await app.go(`/jobs/${jobId(60)}`);
    await expect(page.getByText('Starts as soon as it is its turn.')).toBeVisible();
  });

  test('the page of the waiting job can do the same', async ({ page, app }) => {
    await app.go(`/jobs/${jobId(60)}`);
    await button(page, 'Try now').click();
    await expect(page.getByText('Starts as soon as it is its turn.')).toBeVisible();
    await expect(button(page, 'Try now')).toHaveCount(0);
  });

  test('a job that is tried again has not stopped', async ({ page, app }) => {
    await app.go(`/jobs/${jobId(63)}`);
    await expect(page.getByText('The last attempt failed.')).toBeVisible();
    await expect(page.getByText(/The server tries again by itself at/)).toBeVisible();
    await expect(page.getByText('stopped the job')).toHaveCount(0);
    await expect(button(page, 'Try now')).toHaveCount(0);
  });

  test('skipped jobs explain themselves', async ({ page, app }) => {
    await app.go(`/jobs/${jobId(61)}`);
    await expect(page.getByText('There is nothing to repair on the server.')).toBeVisible();
    await app.go(`/jobs/${jobId(62)}`);
    await expect(page.getByText('The video is already on archive.org')).toBeVisible();
    await expect(link(page.locator('.notice'), 'Open on archive.org')).toBeVisible();
    const kept = jobWith(app.server, 'kept_private');
    await app.go(`/jobs/${kept.id}`);
    await expect(page.getByText(/saved in the private folder of the server and not published/)).toBeVisible();
    await expect(page.locator('main code')).toHaveText(`yt2aorg private publish ${kept.identifier}`);
  });

  test('a job that needs a login is no failure', async ({ page, app }) => {
    await app.go('/');
    await expect(notice(page, '3 jobs wait for a login')).toBeVisible();
    await app.go(`/jobs/${jobWith(app.server, 'session_age').id}`);
    await expect(page.getByText('Waiting for a login')).toBeVisible();
    await expect(page.getByText('the job starts by itself')).toBeVisible();
    await expect(page.getByText('export the cookies of the browser')).toBeVisible();
    await expect(page.locator('main code')).toContainText('yt2aorg sessions add cookies.txt --site');
    // This job belongs to the server, and the bot saves logins only for the jobs of its own users.
    await expect(page.getByText('/sessions')).toHaveCount(0);
    await expect(link(page, 'How to save a login')).toBeVisible();
    await link(page, 'Queue and history').first().click();
    await expect(link(page, 'Stopped: session_age')).toBeVisible();
  });

  test('a login can be added in the bot, too', async ({ page, app }) => {
    const { api } = app.server;
    const user = { id: 123456789, local: false };
    const job = jobWith(app.server, 'session_age');
    job.owner = user;
    api.telegram = true;
    api.role = 'user';
    await app.go(`/jobs/${job.id}`);
    await expect(page.getByText('To add one, send /sessions to the Telegram bot.')).toBeVisible();
    await expect(page.locator('main code')).toHaveCount(0);
  });

  test('comments and chat that are missing are named, and everybody sees the reason', async ({
    page,
    app
  }) => {
    const job = jobWith(app.server, 'extras_incomplete');
    job.owner = { id: 123456789, local: false };
    app.server.api.role = 'user';
    await app.go(`/jobs/${job.id}`);
    await expect(notice(page, 'not everything that belongs next to it')).toBeVisible();
    await expect(page.getByRole('heading', { name: 'Next to the video' })).toBeVisible();
    await expect(page.getByText('212 of about 1,840 saved')).toBeVisible();
    await expect(page.getByText('Not complete: it took longer than extras_timeout allows.')).toBeVisible();
    await expect(page.getByText('Not saved: the site asked for a bot check.')).toBeVisible();
    await expect(page.getByText('Technical details', { exact: true })).toHaveCount(0);
  });

  test('an archived video tells what it lacks', async ({ page, app }) => {
    await app.go(`/jobs/${jobWith(app.server, 'recording_incomplete').id}`);
    await expect(notice(page, 'The end of the stream is missing.')).toContainText(
      'nobody can fetch the rest'
    );
    await expect(link(page, 'Open on archive.org').first()).toBeVisible();
  });
});

test('a job tells what is archived next to its video', async ({ page, app }) => {
  // Before the end it is what was chosen, and afterwards what is there.
  await app.go(`/jobs/${jobId(3)}`);
  await expect(page.getByText('save the most relevant ones')).toBeVisible();
  await expect(page.getByText('At most 500 per video.')).toBeVisible();
  await app.go(`/jobs/${jobId(6)}`);
  await expect(page.getByText('500 of about 1,840 saved')).toBeVisible();
  await expect(page.getByText('The limit in the settings is reached.')).toBeVisible();
  await expect(page.getByText('There is no chat with this video.')).toBeVisible();
  await app.go(`/jobs/${jobId(11)}`);
  await expect(page.getByText('Twitch has no comments under its videos.')).toBeVisible();
  await expect(page.getByText('48,213 saved')).toBeVisible();
  await expect(page.getByText('The last message is at 3:39:44; the video is 3:39:52 long.')).toBeVisible();
  await expect(page.getByText('2 pictures are missing.')).toBeVisible();
  await app.go(`/jobs/${jobId(7)}`);
  await expect(page.getByRole('heading', { name: 'Next to the video' })).toHaveCount(0);
});

test.describe('a queue on hold', () => {
  test.use({ scenario: 'held' });

  test('goes on by itself after new keys', async ({ page, app }) => {
    await app.go('/jobs');
    await expect(
      notice(page, 'The queue is on hold: archive.org did not accept the upload keys.')
    ).toBeVisible();
    await link(page, 'Old bridge').click();
    await expect(page.getByText('Goes on by itself when the problem of the server is solved.')).toBeVisible();
    await link(page, 'Enter new keys').click();
    await expect(notice(page, 'archive.org rejects them. Enter new ones.')).toBeVisible();
    await page.getByLabel('Access key').fill('EXAMPLEaccess001');
    await page.getByLabel('Secret key', { exact: true }).fill('EXAMPLEsecret001');
    await button(page, 'Check and save').click();
    await expect(notice(page, 'archive.org accepts the keys')).toBeVisible();
    await app.go('/');
    await expect(page.getByText('Queue: working')).toBeVisible();
    await expect(page.getByText('Nothing needs your attention.')).toBeVisible();
  });
});

test.describe('a queue that a refused upload holds', () => {
  test.use({ scenario: 'refused' });

  test('says everywhere why nothing starts and what helps', async ({ page, app }) => {
    await app.go('/');
    const hold = notice(page, "No video starts: archive.org's spam check refused an upload");
    await expect(hold).toContainText('info@archive.org');
    await expect(hold).toContainText('does not go on by itself');
    // Every reason for which jobs wait has a notice of its own.
    await expect(notice(page, 'One job waits')).toHaveCount(2);
    await expect(
      page.getByText('After a bot check or a refusal, yours is not used for a while.')
    ).toBeVisible();
    await expect(page.getByText('The first of them goes on by itself at')).toHaveCount(2);
    await app.go('/jobs');
    await expect(
      notice(page, "The queue is on hold: archive.org's spam check refused this upload.")
    ).toBeVisible();
    await expect(
      page.getByText('No job starts until the refused upload is tried again or cancelled.')
    ).toHaveCount(3);
    await link(page, 'Next in line').click();
    await expect(page.getByText('After that this one goes on by itself.')).toBeVisible();
    await app.go(`/jobs/${jobId(4)}`);
    await expect(notice(page, 'archive.org is too busy to take uploads right now.')).toContainText(
      'The next try is at'
    );
    await app.go(`/jobs/${jobId(1)}`);
    await expect(page.getByText('It does not go on by itself.')).toBeVisible();
  });
});

test.describe('an empty server', () => {
  test.use({ scenario: 'empty' });

  test('invites to add something', async ({ page, app }) => {
    await app.go('/');
    await expect(page.getByText('Nothing archived yet')).toBeVisible();
    await app.go('/jobs');
    await expect(page.getByText('The queue is empty.')).toBeVisible();
    await app.go('/jobs?view=attention');
    await expect(page.getByText('No job needs your attention.')).toBeVisible();
    await app.go('/jobs?view=history');
    await expect(page.getByText('No job has finished yet.')).toBeVisible();
    await app.go('/channels');
    await expect(page.getByText('No channel is watched yet')).toBeVisible();
  });
});
