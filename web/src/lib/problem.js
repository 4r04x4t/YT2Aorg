/** @typedef {import('./api/types.js').Job} Job */
/** @typedef {import('./api/types.js').ServerState} ServerState */

/** Only somebody with access to the server can solve these. */
const forAdmins = new Set([
  'space',
  'disk_full',
  'archive_keys',
  'archive_access',
  'archive_spam',
  'uploads_held',
  'held_no_room',
  'cookies_file',
  'route_down',
  'route_not_allowed',
  'routes_forbidden',
  'data_cap',
  'unproven_item',
  'item_uncertain',
  'incomplete_item',
  'side_files_missing',
  'other_streams',
  'members_only',
  'subscribers_only',
  'private_content',
  'kept_private',
  'session_unreadable',
  'attempts_exhausted',
  'tool_missing'
]);

/** A login solves these. Whoever uses the Telegram bot adds it there, an administrator also on the server. */
const byLogin = new Set(['age', 'bot_check', 'session_age', 'session_login', 'session_member']);

/** What a skipped job tells about its next step itself. */
const skippedSteps = new Set([
  'members_only',
  'subscribers_only',
  'private_content',
  'kept_private',
  'not_live',
  'live_handed_over'
]);

/** The video is archived, but something that belongs to it is missing. */
const gaps = new Set(['extras_incomplete', 'recording_incomplete']);

/** Here an item of archive.org stands in the way, and the text says "open it". */
const byItem = new Set([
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
]);

/**
 * @typedef {object} Explanation
 * @property {string} reason key of a text
 * @property {string | null} step key of a text
 * @property {string | null} command
 * @property {boolean} item the item in the way has to be linked
 * @property {boolean} keys the page for the archive.org keys solves it
 * @property {boolean} login a login solves it
 */

/**
 * Says why a job stands still and what to do. The server sends only a key.
 * @param {Job} job
 * @param {boolean} isAdmin
 * @param {(key: string) => boolean} exists whether there is a text
 * @returns {Explanation | null} null when nothing is wrong
 */
export function explain(job, isAdmin, exists) {
  const { state, problem } = job;
  if (!problem) return needsUser(job) ? plain('generic', isAdmin) : null;
  if (state === 'skipped') return explainSkipped(problem, isAdmin, exists);
  const key = exists(`web.problem.${problem.key}.reason`) ? problem.key : 'generic';
  const explanation = plain(key, isAdmin);
  // The step leads to the part of the page that names the gaps, if they are known.
  if (state === 'done' && key === 'extras_incomplete' && !job.extras?.gaps.length) explanation.step = null;
  // A job that is tried again has not stopped.
  if (key === 'generic' && state === 'queued') explanation.reason = 'web.problem.generic.waiting';
  if (!isAdmin) return explanation;
  return { ...explanation, command: problem.command, keys: key === 'archive_keys' };
}

/**
 * What helps when a job has stopped.
 * @param {string} key
 * @param {boolean} isAdmin
 * @returns {string} key of a text
 */
export function stepFor(key, isAdmin) {
  if (!isAdmin && key === 'generic') return 'web.problem.generic_user.step';
  if (!isAdmin && forAdmins.has(key)) return 'web.problem.admin_step';
  return `web.problem.${key}.step`;
}

/**
 * @param {string} key
 * @param {boolean} isAdmin
 * @returns {Explanation}
 */
function plain(key, isAdmin) {
  const step = stepFor(key, isAdmin);
  return {
    reason: `web.problem.${key}.reason`,
    step,
    command: null,
    item: byItem.has(key),
    keys: false,
    login: byLogin.has(key)
  };
}

/**
 * @param {import('./api/types.js').Problem} problem
 * @param {boolean} isAdmin
 * @param {(key: string) => boolean} exists
 * @returns {Explanation}
 */
function explainSkipped({ key, command }, isAdmin, exists) {
  const none = { command: null, item: false, keys: false, login: false };
  if (skippedSteps.has(key)) return { ...plain(key, isAdmin), ...none, command: isAdmin ? command : null };
  if (key === 'already_archived') return { reason: 'web.skipped.already_archived', step: null, ...none };
  const reason = exists(`web.problem.${key}.reason`) ? key : 'generic';
  return { reason: `web.problem.${reason}.reason`, step: 'web.skipped.other', ...none };
}

/**
 * Whether the login that a job needs can be added in the Telegram bot: a job uses only the logins of the
 * person that it belongs to.
 * @param {Job} job
 * @param {import('./api/types.js').Session | null} session
 * @param {ServerState | null} server
 */
export const botTakesLogin = (job, session, server) =>
  Boolean(server?.telegram && !job.owner.local && job.owner.id === session?.user.id);

/**
 * Says when a waiting job starts.
 * @param {Job} job
 * @param {ServerState | null} server
 * @param {number} now
 * @param {boolean} [withAdvice] also what helps when the reason comes back
 * @returns {{key: string, time: string | null} | null}
 */
export function waiting(job, server, now, withAdvice = false) {
  // The upload of a running job waits for the overloaded archive.
  if (isActive(job) && job.problem && job.next_run_at) {
    return { key: 'web.job.archive_busy', time: job.next_run_at };
  }
  if (job.state !== 'queued') return null;
  const stopped = heldBy(job, server);
  if (stopped) return { key: stopped, time: null };
  if (job.next_run_at && Date.parse(job.next_run_at) > now) {
    if (losesStream(job)) return { key: 'web.job.stream_lost', time: job.next_run_at };
    return { key: laterText(job.problem?.key, withAdvice), time: job.next_run_at };
  }
  return { key: 'web.job.waiting', time: null };
}

/**
 * What keeps every job from starting, so that there is no time to name.
 * @param {Job} job
 * @param {ServerState | null} server
 * @returns {string | null} key of a text
 */
function heldBy(job, server) {
  if (uploadsStopped(job, server)) return 'web.job.uploads_held';
  if (server?.ready && server.hold === 'archive_spam') return 'web.job.on_hold_spam';
  if (job.problem?.on_hold) return 'web.job.on_hold';
  if (server && !server.ready) return 'web.job.waiting_setup';
  if (server?.hold === 'uploads_held') return null; // a stream is recorded all the same
  return server?.queue === 'held' ? 'web.job.on_hold' : null;
}

/**
 * Whether the hold of the uploads keeps this job from starting.
 * @param {Job} job
 * @param {ServerState | null} server
 */
function uploadsStopped(job, server) {
  return job.problem?.key === 'uploads_held' || (server?.hold === 'uploads_held' && job.kind !== 'live');
}

/**
 * Whether nobody can fetch later what is not recorded now: Twitch keeps such a stream not at all.
 * @param {Job} job
 */
function losesStream({ kind, site, problem }) {
  const waits = ['bot_check', 'rate_limited', 'live_interrupted'].includes(problem?.key ?? '');
  return waits && kind === 'live' && /(^|\.)twitch\.tv$/.test(site);
}

/** @param {string | undefined} problem @param {boolean} withAdvice */
function laterText(problem, withAdvice) {
  if (!problem) return 'web.job.waiting_until';
  if (problem === 'data_cap') return 'web.job.paused_until';
  return problem === 'bot_check' && withAdvice ? 'web.job.site_paused' : 'web.job.retries_at';
}

/** Only somebody with access to the server can make these waits shorter. */
const repairs = new Set([
  'archive_access',
  'archive_keys',
  'cookies_file',
  'data_cap',
  'disk_full',
  'space',
  'tool_missing'
]);

/**
 * What somebody can do while a job waits, which is not what helps when it has stopped.
 * @param {string} problem
 * @param {boolean} isAdmin
 * @param {(key: string) => boolean} exists
 * @returns {string} key of a text
 */
export function whileWaiting(problem, isAdmin, exists) {
  if (!isAdmin && repairs.has(problem)) return 'web.wait.admin';
  return exists(`web.wait.${problem}`) ? `web.wait.${problem}` : 'web.wait.default';
}

/** @typedef {'check' | 'download' | 'record' | 'upload' | 'verify' | 'done'} StepName */

/** @type {Record<string, number>} */
const positions = { queued: -1, leased: 0, downloading: 1, uploading: 2, verifying: 3, done: 5 };

/**
 * The way of a job from the link to the archive.
 * @param {Job} job
 * @returns {{name: StepName, state: 'done' | 'current' | 'ahead'}[] | null} null when it left this way
 */
export function steps(job) {
  const position = positions[job.state];
  if (position === undefined) return null;
  /** @type {StepName[]} */
  const names = ['check', job.kind === 'live' ? 'record' : 'download', 'upload', 'verify', 'done'];
  return names.map((name, index) => ({
    name,
    state: index < position ? 'done' : index === position ? 'current' : 'ahead'
  }));
}

/**
 * @param {Job} job
 * @returns {string} key of the text for its state
 */
export function stateText(job) {
  return job.kind === 'live' && job.state === 'downloading'
    ? 'web.state.recording'
    : `web.state.${job.state}`;
}

const active = new Set(['leased', 'downloading', 'uploading', 'verifying']);

/** @param {Job} job */
export const isActive = (job) => active.has(job.state);

/**
 * Whether a job has stopped until somebody does something.
 * @param {Job} job
 */
export const needsUser = (job) => ['blocked', 'failed', 'needs_session'].includes(job.state);

/**
 * Whether the video of a job is archived without something that belongs to it.
 * @param {Job} job
 */
export const hasGap = (job) => job.state === 'done' && gaps.has(job.problem?.key ?? '');
