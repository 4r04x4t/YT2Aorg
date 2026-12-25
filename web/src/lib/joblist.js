/** @typedef {import('./api/types.js').Job} Job */
/** @typedef {import('./api/types.js').Progress} Progress */

/**
 * Brings a list up to date without moving it under the finger of the user: what is on the screen is
 * changed in place, what has left disappears, what is new waits until the user asks for it.
 * @param {Job[]} shown
 * @param {Job[]} loaded the same range as the server has it now, in its order
 * @returns {{shown: Job[], waiting: number}}
 */
export function merge(shown, loaded) {
  const known = new Set(shown.map((job) => job.id));
  const last = loaded.findLastIndex((job) => known.has(job.id));
  if (last < 0) return { shown: loaded, waiting: 0 };
  const kept = loaded.filter((job, index) => index > last || known.has(job.id));
  return { shown: kept, waiting: loaded.length - kept.length };
}

/**
 * @param {Job[]} jobs
 * @param {Job} job
 * @returns {Job[]} the same array when the job is not in it
 */
export function replace(jobs, job) {
  return jobs.some((other) => other.id === job.id)
    ? jobs.map((other) => (other.id === job.id ? { ...other, ...job } : other))
    : jobs;
}

/**
 * @param {Job[]} jobs
 * @param {{job_id: string, progress: Progress | null}} event
 */
export function applyProgress(jobs, { job_id: id, progress }) {
  return jobs.some((job) => job.id === id)
    ? jobs.map((job) => (job.id === id ? { ...job, progress } : job))
    : jobs;
}

/** @type {Record<string, string[]>} */
const states = {
  queue: ['queued', 'leased', 'downloading', 'uploading', 'verifying'],
  attention: ['blocked', 'failed', 'needs_session'],
  history: ['done', 'failed', 'skipped', 'cancelled']
};

/**
 * Whether the server would list this job for this question.
 * @param {Job} job
 * @param {{view: string, state: string, q: string}} filter
 */
export function matches(job, { view, state, q }) {
  if (state ? job.state !== state : !states[view]?.includes(job.state)) return false;
  const text = q.toLowerCase();
  return !text || job.url.toLowerCase().includes(text) || job.id.includes(text);
}
