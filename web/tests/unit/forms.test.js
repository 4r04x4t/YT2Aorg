import { describe, expect, it } from 'vitest';
import { exampleBody } from '../../fake/fixtures.js';
import { ApiError, errorText } from '../../src/lib/api/errors.js';
import {
  changesOf,
  draftOf,
  fittingSections,
  problemsOf,
  rebase,
  sectionsOf,
  settingsOf
} from '../../src/lib/channelform.js';
import { chosenCollection, collectionName } from '../../src/lib/collection.js';
import { hasText } from '../../src/lib/i18n.js';
import { checkKeys } from '../../src/lib/keys.js';
import { readLinkFile } from '../../src/lib/linkfile.js';
import { arrange, countRequired, lowSpace, setupState } from '../../src/lib/setup.js';

const channel = exampleBody('channels.get.json');

describe('the form of a channel', () => {
  it('shows a channel and sends back the same', () => {
    const settings = settingsOf(draftOf(channel));
    expect(changesOf(channel, settings)).toEqual({});
    expect(settings.sections).toEqual(channel.sections);
  });

  it('turns hours into seconds and GB into bytes, also with a comma', () => {
    const draft = { ...draftOf(channel), delay: '1,5', data: '2.5', videos: '7', from: '22:00', to: '06:00' };
    expect(settingsOf(draft)).toMatchObject({
      delay_seconds: 5400,
      daily_bytes: 2_500_000_000,
      daily_videos: 7,
      quiet_from: '22:00',
      quiet_to: '06:00'
    });
  });

  it('sends only what the user changed, also when the channel changed meanwhile', () => {
    const before = draftOf({ ...channel, collection: 'collection_a', delay_seconds: 100 });
    const draft = { ...before, backfill: true };
    const elsewhere = draftOf({
      ...channel,
      collection: 'collection_b',
      delay_seconds: 100,
      daily_videos: 9
    });
    rebase(draft, before, elsewhere);
    expect(draft).toMatchObject({ collection: 'collection_b', videos: '9', backfill: true });
    // 100 seconds are 0.028 hours in the form; what nobody touched is not sent back rounded.
    expect(changesOf(settingsOf(elsewhere), settingsOf(draft))).toEqual({ backfill: true });
    // What both changed is what this user wants.
    const both = { ...before, collection: 'collection_c' };
    rebase(both, before, elsewhere);
    expect(changesOf(settingsOf(elsewhere), settingsOf(both))).toEqual({ collection: 'collection_c' });
  });

  it('sends only the changes, and only the schedule that is meant', () => {
    const cron = { ...draftOf(channel), rhythm: 'cron', cron: '0 6 * * *' };
    expect(changesOf(channel, settingsOf(cron))).toEqual({ cron: '0 6 * * *' });
    const scheduled = { ...channel, cron: '0 6 * * *', interval_seconds: null };
    const hourly = { ...draftOf(scheduled), rhythm: '3600' };
    expect(changesOf(scheduled, settingsOf(hourly))).toEqual({ interval_seconds: 3600 });
  });

  it('names every wrong field', () => {
    const draft = {
      ...draftOf(),
      sections: [],
      rhythm: 'cron',
      cron: 'every day',
      from: '22:00',
      delay: '-1',
      videos: 'many',
      data: 'x'
    };
    const problems = problemsOf(draft, true);
    expect(Object.keys(problems).sort()).toEqual(
      [
        'collection',
        'cron',
        'daily_bytes',
        'daily_videos',
        'delay_seconds',
        'quiet_from',
        'sections',
        'url'
      ].sort()
    );
    for (const key of Object.values(problems)) expect(hasText(key)).toBe(true);
    expect(problemsOf(draftOf(channel), false)).toEqual({});
    expect(problemsOf({ ...draftOf(channel), from: '06:00', to: '06:00' }, false)).toHaveProperty(
      'quiet_from'
    );
    expect(problemsOf({ ...draftOf(channel), collection: 'no blanks' }, false)).toHaveProperty('collection');
  });
});

describe('the sections', () => {
  const twitch = 'https://www.twitch.tv/examplestreamer';

  it('are those of the site', () => {
    expect(sectionsOf(twitch)).toEqual(['broadcasts', 'highlights', 'uploads', 'clips']);
    expect(sectionsOf('m.twitch.tv/examplestreamer')).toEqual(sectionsOf(twitch));
    expect(sectionsOf('https://www.youtube.com/@example')).toContain('shorts');
    expect(sectionsOf('https://nottwitch.tv/x')).toContain('shorts');
  });

  it('change with the address, but not the choice of the user', () => {
    const usual = ['videos', 'shorts', 'streams'];
    expect(fittingSections(twitch, usual)).toEqual(['broadcasts']);
    expect(fittingSections(twitch, ['clips'])).toEqual(['clips']);
    expect(fittingSections(twitch, [])).toEqual([]);
    expect(fittingSections('https://www.youtube.com/@example', ['broadcasts'])).toEqual(usual);
    const draft = { ...draftOf(), url: twitch, collection: 'mine', sections: ['clips', 'broadcasts'] };
    expect(settingsOf(draft).sections).toEqual(['broadcasts', 'clips']);
  });
});

describe('the collection', () => {
  it('may be given as an address', () => {
    expect(collectionName(' https://archive.org/details/village_archive?tab=about ')).toBe('village_archive');
    expect(collectionName('village_archive')).toBe('village_archive');
  });

  it('is what was chosen', () => {
    expect(chosenCollection('community', '', 'x')).toEqual({ collection: null, problem: null });
    expect(chosenCollection('public', '', null)).toEqual({ collection: 'opensource_movies', problem: null });
    expect(chosenCollection('test', '', null)).toEqual({ collection: 'test_collection', problem: null });
    expect(chosenCollection('configured', '', 'mine')).toEqual({ collection: 'mine', problem: null });
    expect(chosenCollection('own', 'mine', null)).toEqual({ collection: 'mine', problem: null });
    expect(chosenCollection('own', 'két szó', null).problem).toBe('web.add.collection.invalid');
    expect(chosenCollection('own', '', null).problem).toBe('web.add.collection.invalid');
    expect(chosenCollection(null, '', null).problem).toBe('web.add.collection.required');
  });
});

it('keys are checked for their form', () => {
  expect(checkKeys('EXAMPLEaccess001', 'EXAMPLEsecret001')).toEqual({});
  expect(checkKeys('', 'EXAMPLEsecret001')).toEqual({ access_key: 'web.keys.error.required' });
  expect(checkKeys('two words', 'a\nb345678')).toEqual({
    access_key: 'web.keys.error.format',
    secret_key: 'web.keys.error.format'
  });
});

describe('a file with links', () => {
  const file = (name, text, size = text.length) => ({ name, size, text: async () => text });

  it('is read without mark and with simple line ends', async () => {
    expect(await readLinkFile(file('a.TXT', '\uFEFFone\r\ntwo\r\n'), 100)).toEqual({ text: 'one\ntwo' });
  });

  it('is refused when it is something else', async () => {
    expect(await readLinkFile(file('a.docx', 'x'), 100)).toEqual({ problem: 'web.add.file.not_text' });
    expect(await readLinkFile(file('a.txt', 'P\u0000K'), 100)).toEqual({ problem: 'web.add.file.not_text' });
    expect(await readLinkFile(file('a.txt', 'x', 101), 100)).toEqual({ problem: 'web.add.file.too_large' });
  });
});

describe('the parts of the setup', () => {
  const missing = exampleBody('setup.missing.json').items;
  const ready = exampleBody('setup.check.json').items;

  it('stand with the missing ones first, yt-dlp and Deno together', () => {
    expect(arrange(missing, [])).toEqual([['archive_keys'], ['ytdlp', 'deno'], ['ffmpeg'], ['work_dir']]);
    expect(arrange(ready, []).flat()).toEqual(['archive_keys', 'ytdlp', 'deno', 'ffmpeg', 'work_dir']);
  });

  it('tell a full disk from a folder that cannot be used', () => {
    const folder = { id: 'work_dir', state: 'missing', required: false };
    expect(setupState(folder)).toBe('web.setup.state.low');
    expect(hasText('web.setup.state.low')).toBe(true);
    expect(setupState({ ...folder, required: true })).toBe('web.setup.state.missing');
    expect(lowSpace({ ...folder, state: 'ready' })).toBe(false);
  });

  it('keep their places when they become ready', () => {
    const before = arrange(missing, []);
    expect(arrange(ready, before)).toBe(before);
    const cookies = { id: 'cookies_file', state: 'missing', required: true, detail: null, commands: [] };
    expect(arrange([...ready, cookies], before)).toEqual([...before, ['cookies_file']]);
  });

  it('are counted when they are required', () => {
    expect(countRequired(missing)).toEqual({ total: 5, ready: 1 });
    expect(countRequired([{ ...missing[2], required: false }])).toEqual({ total: 0, ready: 0 });
    expect(setupState({ ...missing[2], required: false })).toBe('web.setup.state.recommended');
    expect(setupState(missing[2])).toBe('web.setup.state.missing');
  });
});

describe('errors', () => {
  const codes = [
    'bad_request login_required admin_only csrf cross_origin https_required not_found job_not_retryable',
    'job_not_cancellable job_replaced queue_limit preview_limit preview_not_ready keys_environment preview_expired',
    'too_large rate_limited links_empty collection_required collection_invalid keys_required keys_format',
    'keys_rejected channel_link channel_sections channel_cron channel_quiet channel_number channel_interval',
    'internal keys_not_saved not_ready channel_bot_check channel_timeout channel_unknown channel_not_allowed',
    'channel_unsafe channel_requests offline'
  ].flatMap((line) => line.split(' '));

  it.each(codes)('%s has a text of its own', (code) => {
    const key = errorText(code, hasText);
    expect(hasText(key)).toBe(true);
    if (code !== 'internal') expect(key).not.toBe('web.error.internal');
  });

  it('that are new are shown as an error of the server', () => {
    expect(errorText('brand_new', hasText)).toBe('web.error.internal');
    expect(new ApiError('x').params).toEqual({});
  });
});
