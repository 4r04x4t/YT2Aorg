import { describe, expect, it } from 'vitest';
import { makeJob, makeProblem, problemKeys } from '../../fake/data.js';
import { catalogs, hasText, languages } from '../../src/lib/i18n.js';
import { explain, stepFor, waiting, whileWaiting } from '../../src/lib/problem.js';

const now = Date.parse('2026-12-23T12:00:00Z');
const later = '2026-12-23T14:00:00Z';
const server = (fields = {}) =>
  /** @type {any} */ ({ ready: true, queue: 'running', hold: null, telegram: false, ...fields });

/** A job with the problem key in one state. */
function stopped(key, state, fields = {}) {
  const job = makeJob(now, 1, { state, ...fields });
  return { ...job, problem: makeProblem(key, job) };
}

const hasBoth = (key) => languages.every((language) => (catalogs[language]?.[key] ?? '').trim() !== '');

describe('every reason has a cause, a next step and a time', () => {
  const cases = problemKeys().flatMap((key) => [true, false].map((isAdmin) => ({ key, isAdmin })));

  it.each(cases)('$key, administrator: $isAdmin', ({ key, isAdmin }) => {
    for (const state of ['blocked', 'failed']) {
      const found = explain(stopped(key, state), isAdmin, hasText);
      expect(hasBoth(found.reason)).toBe(true);
      expect(hasBoth(found.step)).toBe(true);
      expect(found.step).toBe(stepFor(key, isAdmin));
    }
    expect(hasBoth('web.job.never')).toBe(true);
    const queued = stopped(key, 'queued', { next_run_at: later });
    expect(hasBoth(whileWaiting(key, isAdmin, hasText))).toBe(true);
    expect(hasBoth(waiting(queued, server(), now)?.key)).toBe(true);
  });
});

describe('the spam check of archive.org', () => {
  const held = server({ queue: 'held', hold: 'archive_spam' });

  it('keeps every waiting job from starting, also one with a time', () => {
    for (const job of [makeJob(now, 1), stopped('bot_check', 'queued', { next_run_at: later })]) {
      expect(waiting(job, held, now)).toEqual({ key: 'web.job.on_hold_spam', time: null });
    }
    expect(hasBoth('web.job.on_hold_spam')).toBe(true);
  });
});

it('says that a running upload waits for the overloaded archive', () => {
  const busy = stopped('archive_busy', 'uploading', { next_run_at: later });
  expect(waiting(busy, server(), now)).toEqual({ key: 'web.job.archive_busy', time: later });
  expect(waiting(makeJob(now, 1, { state: 'uploading' }), server(), now)).toBe(null);
});

it('sends a user to the administrator only for repairs', () => {
  expect(whileWaiting('data_cap', false, hasText)).toBe('web.wait.admin');
  expect(whileWaiting('data_cap', true, hasText)).toBe('web.wait.data_cap');
  expect(whileWaiting('session_rests', false, hasText)).toBe('web.wait.session_rests');
  expect(whileWaiting('something_new', true, hasText)).toBe('web.wait.default');
});
