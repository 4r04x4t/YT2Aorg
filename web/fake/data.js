// Synthetic jobs, channels and setup items. No name, address or key here belongs to anybody.
import { exampleBody, readTexts } from './fixtures.js';

/** @param {number} at @param {number} seconds */
export const iso = (at, seconds = 0) => new Date(at + seconds * 1000).toISOString().replace(/\.\d+Z$/, 'Z');

/** @param {number} number */
export const jobId = (number) => (0x5eed00 + number).toString(16).padStart(32, '0');

const model = exampleBody('jobs.get-downloading.json');
/** What the item of a finished job holds next to the video. */
const held = exampleBody('jobs.get-done.json').extras.held;

const activeStates = ['leased', 'downloading', 'uploading', 'verifying'];
const endedStates = ['done', 'skipped', 'cancelled'];

/** Derived fields follow the rules of section 7.6. */
export function settleJob(job) {
  job.can_retry = ['failed', 'blocked', 'needs_session', 'cancelled'].includes(job.state);
  job.can_cancel = !endedStates.includes(job.state);
  if (!activeStates.includes(job.state)) job.progress = null;
  return job;
}

export const isActive = (job) => activeStates.includes(job.state);

/**
 * @param {number} now
 * @param {number} number
 * @param {object} fields what differs from an ordinary waiting video
 */
export function makeJob(now, number, fields = {}) {
  const state = fields.state ?? 'queued';
  const name = `EXAMPLE${String(number + 1).padStart(4, '0')}`;
  const age = 1200 + number * 60;
  const ended = !activeStates.includes(state) && state !== 'queued';
  return settleJob({
    ...structuredClone(model),
    id: jobId(number),
    url: `https://www.youtube.com/watch?v=${name}`,
    title: `Example video ${number + 1}`,
    state,
    identifier: state === 'queued' ? null : `youtube-${name}`,
    item_url: ['done', 'skipped'].includes(state) ? `https://archive.org/details/youtube-${name}` : null,
    attempts: state === 'queued' ? 0 : 1,
    progress: null,
    created_at: iso(now, -age),
    updated_at: iso(now, -age / 2),
    started_at: state === 'queued' ? null : iso(now, -age + 60),
    finished_at: ended ? iso(now, -age / 2) : null,
    extras: { ...structuredClone(model.extras), held: state === 'done' ? structuredClone(held) : null },
    ...fields
  });
}

/**
 * @param {number} now
 * @param {'download' | 'upload'} step
 * @param {string} file
 * @param {number} done
 * @param {number} total
 * @param {number} speed
 */
export function makeProgress(now, step, file, done, total, speed) {
  return {
    step,
    file,
    done_bytes: Math.round(done),
    total_bytes: total,
    total_estimated: false,
    bytes_per_second: speed,
    seconds_left: total ? Math.max(1, Math.round((total - done) / speed)) : null,
    updated_at: iso(now)
  };
}

const heldKeys = ['archive_keys', 'cookies_file', 'disk_full'];
const withItem = [
  'identifier_taken',
  'item_uncertain',
  'unproven_item',
  'incomplete_item',
  'side_files_missing',
  'partial_item',
  'other_streams',
  'remote_file_differs',
  'archive_busy_partial',
  'upload_unlisted'
];
const prefix = 'yt2aorg';

/** @type {Record<string, (job: any) => string>} */
const commands = {
  incomplete_item: (job) => `${prefix} jobs retry --item-is-mine ${job.id}`,
  side_files_missing: (job) => `${prefix} jobs retry --item-is-mine ${job.id}`,
  unproven_item: (job) => `${prefix} jobs retry --item-is-mine ${job.id}`,
  age: () => `${prefix} sessions add cookies.txt --site youtube.com --age-verified`,
  bot_check: () => `${prefix} sessions add cookies.txt --site youtube.com`,
  session_age: () => `${prefix} sessions add cookies.txt --site youtube.com --age-verified`,
  session_login: () => `${prefix} sessions add cookies.txt --site youtube.com`,
  session_member: () => `${prefix} sessions add cookies.txt --site youtube.com --member`,
  kept_private: (job) => `${prefix} private publish ${job.identifier}`,
  members_only: () => `${prefix} channels set all --members-only keep-private`
};

/** Every key that has a text; the page must know what to say about each of them. */
export function problemKeys() {
  return Object.keys(readTexts())
    .map((key) => /^web\.problem\.(\w+)\.reason$/.exec(key)?.[1])
    .filter((key) => key !== undefined);
}

/** @param {string} key @param {any} job */
export function makeProblem(key, job) {
  return {
    key,
    on_hold: false,
    continues: false,
    command: commands[key]?.(job) ?? null,
    detail: key === 'generic' ? 'archive: verify: unexpected answer 599' : `example detail for ${key}`
  };
}

/** @param {number} now @param {number} number @param {string} key @param {object} fields */
export function makeProblemJob(now, number, key, fields = {}) {
  const job = makeJob(now, number, { state: 'blocked', ...fields });
  job.problem = makeProblem(key, job);
  if (withItem.includes(key)) job.item_url = `https://archive.org/details/${job.identifier}`;
  if (heldKeys.includes(key) && job.state === 'queued') {
    job.problem.on_hold = true;
    job.problem.continues = true;
  }
  return job;
}

const channelModel = exampleBody('channels.get.json');

/** @param {number} now @param {number} number @param {object} fields */
export function makeChannel(now, number, fields = {}) {
  const id = `UCExample${number}Channel${'0'.repeat(9)}`.slice(0, 24);
  const channel = {
    ...structuredClone(channelModel),
    id,
    url: `https://www.youtube.com/channel/${id}`,
    name: number === 0 ? channelModel.name : `Example channel ${number}`,
    last_checked_at: iso(now, -600),
    next_check_at: iso(now, 300),
    created_at: iso(now, -3 * 86400),
    ...fields
  };
  return settleChannel(channel);
}

export function settleChannel(channel) {
  channel.state = channel.paused ? 'paused' : channel.auto ? 'automatic' : 'manual';
  return channel;
}

/** @param {number} now */
export function makeVideos(now) {
  const states = [
    ['Snow on the hill', 'pending', -900],
    ['Choir rehearsal, live', 'live', -3600],
    ['Harbour at dawn', 'public', -86400],
    ["Members' evening", 'members_only', -90000],
    ['Old ferry timetable', 'unavailable', -200000],
    ['Autumn walk', 'older', -400000]
  ];
  return states.map(([title, state, age], index) => ({
    id: `EXAMPLE1${String(index).padStart(3, '0')}`,
    url: `https://www.youtube.com/watch?v=EXAMPLE1${String(index).padStart(3, '0')}`,
    title,
    state,
    published_at: state === 'members_only' ? null : iso(now, Number(age)),
    updated_at: iso(now, Number(age) + 300)
  }));
}

export const setupMissing = () => exampleBody('setup.missing.json').items;
export const setupReady = () => exampleBody('setup.check.json').items;
