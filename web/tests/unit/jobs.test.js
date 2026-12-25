import { describe, expect, it } from 'vitest';
import { makeJob, makeProblem, problemKeys } from '../../fake/data.js';
import { hasText } from '../../src/lib/i18n.js';
import { applyProgress, matches, merge, replace } from '../../src/lib/joblist.js';
import { extrasRows } from '../../src/lib/jobextras.js';
import {
  botTakesLogin,
  explain,
  hasGap,
  needsUser,
  stateText,
  steps,
  waiting
} from '../../src/lib/problem.js';

const now = Date.parse('2026-12-23T12:00:00Z');
const job = (number, fields) => makeJob(now, number, fields);
const ids = (jobs) => jobs.map((one) => one.id);

describe('merge', () => {
  const [a, b, c, d] = [1, 2, 3, 4].map((number) => job(number));

  it('keeps new jobs back and counts them', () => {
    expect(merge([b, c], [a, b, c])).toEqual({ shown: [b, c], waiting: 1 });
  });

  it('changes rows in place and drops what has left', () => {
    const later = { ...c, state: 'leased' };
    expect(merge([b, c], [later])).toEqual({ shown: [later], waiting: 0 });
  });

  it('adds older jobs at the end, because they push nothing away', () => {
    expect(ids(merge([b, c], [b, c, d]).shown)).toEqual(ids([b, c, d]));
  });

  it('shows everything when nothing was on the screen', () => {
    expect(merge([], [a, b])).toEqual({ shown: [a, b], waiting: 0 });
    expect(merge([c], [a, b])).toEqual({ shown: [a, b], waiting: 0 });
  });
});

describe('events', () => {
  it('change only the job they are about', () => {
    const list = [job(1), job(2)];
    expect(replace(list, { ...job(2), state: 'leased' })[1].state).toBe('leased');
    expect(replace(list, job(9))).toBe(list);
    expect(applyProgress(list, { job_id: list[0].id, progress: { done_bytes: 1 } })[0].progress).toEqual({
      done_bytes: 1
    });
    expect(applyProgress(list, { job_id: 'x', progress: null })).toBe(list);
  });

  it('keep what only the page of the job knows', () => {
    // Jobs in lists and events have no field for this.
    const { live: _live, ...listed } = job(1);
    const [known] = replace([{ ...listed, live: { parts_uploaded: 3 } }], listed);
    expect(known.live).toEqual({ parts_uploaded: 3 });
  });
});

it('matches asks the same as the server', () => {
  const failed = job(3, { state: 'failed' });
  expect(matches(failed, { view: 'attention', state: '', q: '' })).toBe(true);
  expect(matches(failed, { view: 'history', state: '', q: 'example0004' })).toBe(true);
  expect(matches(failed, { view: 'history', state: 'done', q: '' })).toBe(false);
  expect(matches(failed, { view: 'queue', state: '', q: '' })).toBe(false);
  expect(matches(failed, { view: 'attention', state: '', q: 'nothing' })).toBe(false);
});

describe('explain', () => {
  const stopped = (key) => {
    const one = job(1, { state: 'blocked' });
    return { ...one, problem: makeProblem(key, one) };
  };

  it.each(problemKeys())('has a reason and a step for %s', (key) => {
    for (const isAdmin of [true, false]) {
      const { reason, step } = explain(stopped(key), isAdmin, hasText);
      expect(reason).toBe(`web.problem.${key}.reason`);
      expect(hasText(reason)).toBe(true);
      expect(hasText(step)).toBe(true);
    }
  });

  it('shows commands to administrators only', () => {
    expect(explain(stopped('incomplete_item'), true, hasText).command).toContain('--item-is-mine');
    const user = explain(stopped('incomplete_item'), false, hasText);
    expect(user).toMatchObject({ command: null, step: 'web.problem.admin_step' });
    expect(explain(stopped('archive_keys'), true, hasText).keys).toBe(true);
    expect(explain(stopped('archive_keys'), false, hasText).keys).toBe(false);
  });

  it('knows what to say about a key or a failure that it does not know', () => {
    expect(explain(stopped('something_new'), true, hasText).reason).toBe('web.problem.generic.reason');
    expect(explain(job(1, { state: 'failed' }), false, hasText).step).toBe('web.problem.generic_user.step');
    expect(explain(job(1), true, hasText)).toBe(null);
  });

  it('does not say that a job stopped which is tried again', () => {
    const again = { ...stopped('something_new'), state: 'queued' };
    expect(explain(again, true, hasText)?.reason).toBe('web.problem.generic.waiting');
  });

  it('explains skipped jobs', () => {
    const skipped = (key) => ({ ...stopped(key), state: 'skipped' });
    expect(explain(skipped('already_archived'), true, hasText)).toMatchObject({
      reason: 'web.skipped.already_archived',
      step: null
    });
    expect(explain(skipped('live_not_finished'), true, hasText)).toMatchObject({
      reason: 'web.problem.live_not_finished.reason',
      step: 'web.skipped.other'
    });
    // What was kept back can be published later, but only by an administrator.
    const kept = skipped('kept_private');
    const step = 'web.problem.kept_private.step';
    expect(explain(kept, true, hasText)).toMatchObject({ step, command: kept.problem.command });
    expect(kept.problem.command).toContain('private publish');
    expect(explain(kept, false, hasText)).toMatchObject({ step: 'web.problem.admin_step', command: null });
  });

  it('says how to add a login, to everybody in a way that they have', () => {
    const waits = { ...stopped('session_member'), state: 'needs_session' };
    expect(explain(waits, true, hasText)).toMatchObject({
      step: 'web.problem.session_member.step',
      command: waits.problem.command,
      login: true
    });
    expect(explain(waits, false, hasText)).toMatchObject({
      step: 'web.problem.session_member.step',
      command: null,
      login: true
    });
    expect(needsUser(waits)).toBe(true);
  });

  it('names the bot only to somebody whose login helps there', () => {
    const session = /** @type {any} */ ({ user: { id: 123456789, local: false, role: 'admin' } });
    const server = /** @type {any} */ ({ telegram: true });
    const own = job(1, { owner: { id: 123456789, local: false } });
    expect(botTakesLogin(own, session, server)).toBe(true);
    expect(botTakesLogin(own, session, { ...server, telegram: false })).toBe(false);
    expect(botTakesLogin(own, session, null)).toBe(false);
    // Jobs of the server and of somebody else do not use what this person sends to the bot.
    expect(botTakesLogin(job(1, { owner: { id: 0, local: true } }), session, server)).toBe(false);
    expect(botTakesLogin(job(1, { owner: { id: 5, local: false } }), session, server)).toBe(false);
  });

  it('tells what an archived video lacks', () => {
    const partly = { ...stopped('recording_incomplete'), state: 'done' };
    expect(hasGap(partly)).toBe(true);
    expect(explain(partly, false, hasText)?.reason).toBe('web.problem.recording_incomplete.reason');
    expect(hasGap(job(1, { state: 'done' }))).toBe(false);
    // Lists do not have the gaps, and a page never points to a part that is not there.
    const gap = { ...stopped('extras_incomplete'), state: 'done' };
    expect(explain(gap, true, hasText)?.step).toBe(null);
    const extras = {
      ...gap.extras,
      gaps: [{ extra: 'chat', gap: 'missing', reason: 'failed', pictures: null }]
    };
    expect(explain({ ...gap, extras }, true, hasText)?.step).toBe('web.problem.extras_incomplete.step');
  });
});

describe('waiting', () => {
  const running = { ready: true, queue: 'running' };
  const later = '2026-12-23T13:07:00Z';
  const check = job(1, { next_run_at: later });

  it('says when a job starts', () => {
    expect(waiting(job(1), running, now)).toEqual({ key: 'web.job.waiting', time: null });
    expect(waiting(check, running, now)).toEqual({ key: 'web.job.waiting_until', time: later });
    expect(waiting(check, running, Date.parse(later))).toEqual({ key: 'web.job.waiting', time: null });
    const paused = (problem) => ({ ...check, problem: makeProblem(problem, check) });
    expect(waiting(paused('data_cap'), running, now)?.key).toBe('web.job.paused_until');
    expect(waiting(paused('generic'), running, now)?.key).toBe('web.job.retries_at');
    // Only somebody who can set cookies or a proxy is told that they help.
    expect(waiting(paused('bot_check'), running, now)?.key).toBe('web.job.retries_at');
    expect(waiting(paused('bot_check'), running, now, true)?.key).toBe('web.job.site_paused');
    expect(waiting(job(1, { state: 'done' }), running, now)).toBe(null);
    // Twitch keeps nothing of such a stream, so waiting costs footage.
    const stream = { ...paused('bot_check'), kind: 'live', site: 'www.twitch.tv' };
    expect(waiting(stream, running, now)?.key).toBe('web.job.stream_lost');
    expect(waiting({ ...stream, site: 'nottwitch.tv' }, running, now)?.key).toBe('web.job.retries_at');
  });

  it('says what the server is missing', () => {
    expect(waiting(job(1), { ready: false, queue: 'paused' }, now)?.key).toBe('web.job.waiting_setup');
    expect(waiting(job(1), { ready: true, queue: 'held' }, now)?.key).toBe('web.job.on_hold');
    const held = { ...job(1), problem: { key: 'archive_keys', on_hold: true } };
    expect(waiting(held, null, now)?.key).toBe('web.job.on_hold');
  });

  it('records streams while uploads are held', () => {
    const server = { ready: true, queue: 'held', hold: 'uploads_held' };
    expect(waiting(job(1), server, now)?.key).toBe('web.job.uploads_held');
    const stream = job(1, { kind: 'live' });
    expect(waiting(stream, server, now)?.key).toBe('web.job.waiting');
    const recorded = { ...stream, problem: { key: 'uploads_held', on_hold: true } };
    expect(waiting(recorded, server, now)?.key).toBe('web.job.uploads_held');
    const noRoom = { ...stream, next_run_at: later, problem: { key: 'held_no_room' } };
    expect(waiting(noRoom, server, now)).toEqual({ key: 'web.job.retries_at', time: later });
  });
});

describe('steps', () => {
  const at = (state, kind = 'video') =>
    steps(job(1, { state, kind }))?.map((step) => `${step.name}:${step.state}`);

  it('follow the job', () => {
    expect(at('queued')).toEqual([
      'check:ahead',
      'download:ahead',
      'upload:ahead',
      'verify:ahead',
      'done:ahead'
    ]);
    expect(at('uploading')).toEqual([
      'check:done',
      'download:done',
      'upload:current',
      'verify:ahead',
      'done:ahead'
    ]);
    expect(at('downloading', 'live')?.[1]).toBe('record:current');
    expect(at('done')?.every((step) => step.endsWith(':done'))).toBe(true);
    for (const state of ['blocked', 'needs_session', 'failed', 'skipped', 'cancelled']) {
      expect(at(state)).toBe(undefined);
    }
  });

  it('and the state has a text for everything', () => {
    expect(stateText(job(1, { state: 'downloading', kind: 'live' }))).toBe('web.state.recording');
    const states = ['queued', 'leased', 'downloading', 'uploading', 'verifying', 'done', 'blocked'];
    for (const state of [...states, 'needs_session']) {
      expect(hasText(stateText(job(1, { state })))).toBe(true);
    }
  });
});

describe('extrasRows', () => {
  const plan = {
    comments: 'top',
    comment_limits: { top: 500, all: 5000 },
    chat: 'messages+avatars',
    comment_count: null,
    recording: false,
    emotes: false,
    no_comments: null,
    no_chat: null
  };
  const chat = {
    events: 12,
    last_seconds: 60,
    length_seconds: 3600,
    avatars: true,
    emotes: false,
    missing_pictures: 0,
    incomplete: false
  };
  /** @param {string} state @param {object} [extras] */
  const rows = (state, extras = {}) =>
    extrasRows(job(1, { state, extras: { plan, held: null, gaps: [], ...extras } })).map(({ lines }) =>
      lines.map(({ key, params, reason }) => [key.replace(/^web\.(add|job)\.extras\./, ''), params ?? reason])
    );

  it('says what a waiting job is going to archive', () => {
    expect(rows('queued')).toEqual([
      [
        ['comments.top', undefined],
        ['comments_help', { limit: 500 }]
      ],
      [['chat.avatars', undefined]]
    ]);
    const twitch = { ...plan, comments: 'off', no_comments: 'site', emotes: true };
    expect(rows('uploading', { plan: twitch }).map(([[key]]) => key)).toEqual([
      'no_comments.site',
      'chat.emotes'
    ]);
    expect(rows('downloading', { plan: { ...plan, comments: 'off', recording: true } })).toHaveLength(1);
    expect(
      rows('blocked', { plan: { ...plan, comments: 'off', chat: 'off' } }).map(([[key]]) => key)
    ).toEqual(['comments.off', 'chat.off']);
  });

  it('says what the item of a finished job holds', () => {
    const held = {
      comments: { count: 500, total: 1840, cut: 'size' },
      chat: { ...chat, missing_pictures: 2 }
    };
    expect(rows('done', { held })).toEqual([
      [
        ['saved_of', { count: 500, total: 1840 }],
        ['cut.limit', undefined]
      ],
      [
        ['saved', { count: 12 }],
        ['last', { last: '1:00', length: '1:00:00' }],
        ['with.avatars', undefined],
        ['pictures', { count: 2 }]
      ]
    ]);
    // A few hidden comments are no gap, and nothing is claimed about a chat that is not there.
    const complete = { comments: { count: 98, total: 100, cut: null }, chat: null };
    expect(rows('done', { held: complete })).toEqual([
      [['saved', { count: 98 }]],
      [['no_chat.video', undefined]]
    ]);
  });

  it('says what is missing, and why', () => {
    const gaps = [
      { extra: 'comments', gap: 'part', reason: 'timeout', pictures: null },
      { extra: 'chat', gap: 'missing', reason: 'bot_check', pictures: null }
    ];
    const held = { comments: { count: 3, total: 9, cut: 'stopped' }, chat: null };
    const missing = ['gap.missing', 'web.job.extras.reason.bot_check'];
    expect(rows('done', { held, gaps })).toEqual([
      [
        ['saved_of', { count: 3, total: 9 }],
        ['gap.part', 'web.job.extras.reason.timeout']
      ],
      [missing]
    ]);
    // An older version did not note what it archived, so only the gap is known.
    expect(rows('done', { gaps: gaps.slice(1) })).toEqual([[missing]]);
  });

  it('says nothing that is not known', () => {
    expect(rows('done')).toEqual([]);
    expect(rows('skipped')).toEqual([]);
    expect(rows('cancelled')).toEqual([]);
    expect(extrasRows({ ...job(1), extras: undefined })).toEqual([]);
  });
});
