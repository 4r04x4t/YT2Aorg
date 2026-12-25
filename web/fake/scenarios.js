// Situations of the server, each with everything the page can ask for. See section 10 of the specification.
import { FakeApi } from './api.js';
import {
  iso,
  jobId,
  makeChannel,
  makeJob,
  makeProblem,
  makeProblemJob,
  makeProgress,
  makeVideos,
  problemKeys,
  setupMissing,
  setupReady
} from './data.js';
import { exampleBody } from './fixtures.js';

const user = { id: 123456789, local: false };

/** Midnight in Budapest at the first of the next month, like the contract says for its server. */
function nextMonth(now) {
  const date = new Date(now);
  return iso(Date.UTC(date.getUTCFullYear(), date.getUTCMonth() + 1, 0, 23));
}

/** A finished past broadcast: its chat is archived, and there are never comments. */
function streamExtras() {
  const { plan } = exampleBody('jobs.get-done.json').extras;
  const chat = {
    events: 48213,
    last_seconds: 13184,
    length_seconds: 13192,
    avatars: false,
    emotes: true,
    missing_pictures: 2,
    incomplete: false
  };
  return {
    plan: { ...plan, comments: 'off', no_comments: 'site', chat: 'messages+avatars', emotes: true },
    held: { comments: null, chat },
    gaps: []
  };
}

function busyJobs(now) {
  const recorded = { parts_uploaded: 3, from_start: false, first_captured_at: iso(now, -6300) };
  return [
    makeJob(now, 3, { title: 'Lantern workshop' }),
    makeJob(now, 8, { title: 'Bell tower, winter light' }),
    makeJob(now, 10, {
      title: 'Evening concert',
      kind: 'live',
      next_run_at: iso(now, 30 * 3600)
    }),
    makeJob(now, 2, {
      title: 'Town council, live',
      kind: 'live',
      state: 'downloading',
      live: recorded,
      extras: exampleBody('jobs.get-recording.json').extras
    }),
    makeJob(now, 1, {
      title: 'Night train, part 2',
      state: 'uploading',
      collection: 'test_collection',
      progress: makeProgress(now, 'upload', 'EXAMPLE0002.webm', 73400320, 209715200, 2097152)
    }),
    makeJob(now, 0, {
      title: 'Harbour at dawn',
      state: 'downloading',
      progress: makeProgress(now, 'download', 'EXAMPLE0001.f137.mp4', 157286400, 419430400, 5242880)
    }),
    makeProblemJob(now, 4, 'incomplete_item', { title: 'Unfinished rehearsal' }),
    makeJob(now, 6, { title: 'Winter market', state: 'done', collection: 'test_collection' }),
    makeJob(now, 7, {
      title: 'Market opening',
      state: 'skipped',
      problem: { key: 'already_archived', on_hold: false, continues: false, command: null, detail: null }
    }),
    makeJob(now, 11, { title: 'Ice skating on the lake', state: 'done', extras: streamExtras() }),
    makeJob(now, 12, { title: 'Bridge inspection', state: 'cancelled' })
  ];
}

function fresh(api) {
  api.items = setupMissing();
  api.keys = exampleBody('keys.missing.json');
  api.siteRoutes = [];
  // After the keys, somebody "runs the commands" in a terminal.
  api.onKeys = () => {
    api.plan = [null, null, null, 'ytdlp', 'deno', null, null, null, 'ffmpeg'];
  };
}

function busy(api) {
  const now = api.now();
  api.jobs = busyJobs(now);
  api.nextJob = 20;
  api.channels = [
    makeChannel(now, 1, { name: 'Village chronicle' }),
    makeChannel(now, 2, {
      // Added by its permanent address, and not looked at yet.
      name: null,
      paused: true,
      collection: 'village_archive',
      sections: ['streams'],
      videos: { waiting: 0, streams: 0, members: 3, unavailable: 0, over_limit: 0 }
    })
  ];
  api.nextChannel = 3;
  api.places.video = 2;
  api.cap = { ...exampleBody('overview.busy.json').data_cap, resets_at: nextMonth(now) };
}

function held(api) {
  const now = api.now();
  api.hold = 'archive_keys';
  api.keys = { ...exampleBody('keys.accepted.json'), state: 'rejected' };
  const waiting = makeJob(now, 5, { title: 'Old bridge' });
  waiting.problem = { ...makeProblem('archive_keys', waiting), on_hold: true, continues: true };
  api.jobs = [waiting, makeJob(now, 6, { title: 'Winter market', state: 'done' })];
  api.nextJob = 20;
}

/** archive.org's spam check has refused an upload, and other jobs wait for reasons of their own. */
function refused(api) {
  const now = api.now();
  api.hold = 'archive_spam';
  const spam = makeProblemJob(now, 1, 'archive_spam', { title: 'Refused video', state: 'blocked' });
  const rests = makeJob(now, 2, { title: 'Behind a login', attempts: 1, next_run_at: iso(now, 7200) });
  rests.problem = { ...makeProblem('session_rests', rests), continues: true };
  const unreachable = makeJob(now, 3, { title: 'No answer', attempts: 1, next_run_at: iso(now, 600) });
  unreachable.problem = { ...makeProblem('site_unreachable', unreachable), continues: true };
  const overloaded = makeJob(now, 4, {
    title: 'Busy upload',
    state: 'uploading',
    next_run_at: iso(now, 600)
  });
  overloaded.problem = { ...makeProblem('archive_busy', overloaded), continues: true };
  api.jobs = [spam, rests, unreachable, makeJob(now, 5, { title: 'Next in line' }), overloaded];
  api.nextJob = 20;
}

function attention(api) {
  const now = api.now();
  /** @type {Record<string, string>} */
  const states = {
    generic: 'failed',
    session_age: 'needs_session',
    session_login: 'needs_session',
    session_member: 'needs_session',
    kept_private: 'skipped',
    members_only: 'skipped',
    extras_incomplete: 'done',
    recording_incomplete: 'done'
  };
  api.jobs = problemKeys().map((key, index) =>
    makeProblemJob(now, index, key, { title: `Stopped: ${key}`, state: states[key] ?? 'blocked' })
  );
  const gap = api.jobs.find((job) => job.problem.key === 'extras_incomplete');
  gap.extras.held.comments = { count: 212, total: 1840, cut: 'stopped' };
  gap.extras.gaps = [
    { extra: 'comments', gap: 'part', reason: 'timeout', pictures: null },
    { extra: 'chat', gap: 'missing', reason: 'bot_check', pictures: null }
  ];
  const paused = makeJob(now, 60, { title: 'Paused by the site', attempts: 1, next_run_at: iso(now, 4020) });
  paused.problem = { ...makeProblem('bot_check', paused), continues: true };
  api.sites = [{ site: 'youtube.com', until: iso(now, 4020) }];
  const again = makeJob(now, 63, { title: 'Tried again soon', attempts: 1, next_run_at: iso(now, 600) });
  again.problem = { ...makeProblem('generic', again), continues: true };
  const skipped = makeJob(now, 61, { title: 'Not over yet', state: 'skipped', item_url: null });
  skipped.problem = makeProblem('live_not_finished', skipped);
  const exists = makeJob(now, 62, { title: 'Market opening', state: 'skipped' });
  exists.problem = { ...makeProblem('already_archived', exists), detail: null };
  api.jobs.push(paused, again, skipped, exists);
  api.nextJob = 80;
  api.disk = { free_bytes: 1500000000, reserve_bytes: 1000000000 };
  api.channels = [
    makeChannel(now, 1, {
      url: 'https://www.twitch.tv/examplestreamer/videos?filter=archives&sort=time',
      name: 'examplestreamer',
      collection: 'test_collection',
      sections: ['broadcasts'],
      daily_videos: 2,
      videos: { waiting: 2, streams: 1, members: 0, unavailable: 0, over_limit: 1 },
      deletion: { started_at: null, earliest: iso(now, 4 * 86_400), latest: iso(now, 51 * 86_400) },
      trouble: { code: 'no_answer', failures: 4, since: iso(now, -7200) },
      skips_streams: true,
      nobody_keeps: true
    })
  ];
}

/** The queue runs, but yt-dlp has disappeared since. */
function lostPart(api) {
  busy(api);
  api.started = true;
  const missing = setupMissing().find((item) => item.id === 'ytdlp');
  api.items = setupReady().map((item) => (item.id === 'ytdlp' ? missing : item));
}

const longTitle = 'A very long title that goes on about the harbour, the ferry and the weather '
  .repeat(5)
  .slice(0, 300);
const oddTitles = [
  longTitle,
  'رحلة إلى الميناء القديم عند الفجر',
  '夜明けの港と古い灯台の記録',
  '<script>alert("title")</script><b>bold</b>',
  'NoSpacesAtAll'.repeat(20),
  null
];

function large(api) {
  const now = api.now();
  const states = ['queued', 'queued', 'done', 'blocked', 'done', 'skipped', 'cancelled'];
  const usual = 500 - oddTitles.length;
  api.jobs = Array.from({ length: 500 }, (_, index) => {
    const state = states[index % states.length] ?? 'queued';
    // The oldest ones come next, so they are the first in the queue.
    const odd = index >= usual;
    const title = odd ? oddTitles[index - usual] : `Example video ${index + 1}`;
    const fields = { title, state: odd ? 'queued' : state };
    return fields.state === 'blocked'
      ? makeProblemJob(now, index, 'unavailable', fields)
      : makeJob(now, index, fields);
  });
  api.nextJob = 600;
  api.channels = Array.from({ length: 60 }, (_, index) => makeChannel(now, index + 1));
  for (const [index, name] of oddTitles.entries()) api.channels[index].name = name;
  api.videos = oddTitles.map((title, index) => ({ ...makeVideos(now)[index % 6], id: `ODD${index}`, title }));
  api.queueLimit = 1000;
  api.frozen = false;
}

function userRole(api) {
  busy(api);
  api.role = 'user';
  api.telegram = true;
  const now = api.now();
  const own = makeProblemJob(now, 30, 'space', { title: 'Too large for the server', owner: user });
  own.id = jobId(30);
  const generic = makeProblemJob(now, 31, 'generic', {
    title: 'Stopped twice',
    owner: user,
    state: 'failed'
  });
  api.jobs.unshift(own, generic);
  for (const job of api.jobs.slice(2, 6)) job.owner = user;
  const running = api.jobs.find((job) => job.state === 'downloading' && job.kind === 'video');
  if (running) running.owner = user;
  api.channels[0].owner = user;
}

/** Every code that a write can fail with, in turn. */
const failures = [
  [400, 'bad_request', {}],
  [403, 'csrf', {}],
  [404, 'not_found', {}],
  [409, 'queue_limit', { limit: 100 }],
  [409, 'preview_limit', { minutes: 15 }],
  [409, 'job_replaced', {}],
  [413, 'too_large', {}],
  [429, 'rate_limited', { seconds: 5 }],
  [500, 'internal', {}],
  [500, 'keys_not_saved', { path: '/var/lib/yt2aorg/ia.ini', command: 'yt2aorg setup --skip-tools' }],
  [503, 'not_ready', {}]
];

/** @type {Record<string, (api: any) => void>} */
export const scenarios = {
  fresh,
  empty: () => {},
  busy,
  held,
  refused,
  attention,
  lost_part: lostPart,
  large,
  user: userRole,
  offline(api) {
    busy(api);
    api.outage = { from: 5, until: 25 };
  },
  polling(api) {
    busy(api);
    api.streamAllowed = false;
  },
  slow(api) {
    busy(api);
    api.delay = 3000;
  },
  errors(api) {
    busy(api);
    api.failures = structuredClone(failures);
  },
  lost(api) {
    api.loseFirst = new Set();
  }
};

/**
 * @param {string} name
 * @param {{now?: () => number}} [options]
 */
export function createScenario(name, options) {
  const fill = scenarios[name];
  if (!fill) throw new Error(`unknown scenario ${name}; there are ${Object.keys(scenarios).join(', ')}`);
  const api = new FakeApi(options);
  api.items = setupReady();
  fill(api);
  return api;
}
