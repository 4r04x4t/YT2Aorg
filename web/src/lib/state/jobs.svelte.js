import { onDestroy, untrack } from 'svelte';
import { applyProgress, matches, merge, replace } from '../joblist.js';
import { address } from '../router.js';
import { keepFresh } from './resource.svelte.js';
import { onEvent } from './server.svelte.js';
import { api, onSessionEnd } from './session.svelte.js';

/** @typedef {import('../api/types.js').Job} Job */
/** @typedef {{view: string, state: string, q: string}} Filter */
/** @typedef {{jobs: Job[], more: boolean}} Range */

const page = 50;
const most = 100;

/** The last lists, so that the way back from a job shows the list at once and where it was. */
/** @type {Map<string, Range>} */
const visited = new Map();
onSessionEnd(() => visited.clear());

/**
 * @param {Filter} filter
 * @param {number} count
 * @param {AbortSignal} signal
 * @returns {Promise<Range>}
 */
async function loadRange(filter, count, signal) {
  // A job that arrives between two requests moves the others, and one of them comes twice.
  /** @type {Map<string, Job>} */
  const jobs = new Map();
  for (let offset = 0; ;) {
    const limit = Math.min(most, count - offset);
    const query = { ...filter, limit: String(limit), offset: String(offset) };
    const answer = await api.get(address('/jobs', query), { signal });
    for (const job of answer.jobs) if (!jobs.has(job.id)) jobs.set(job.id, job);
    offset += limit;
    if (!answer.has_more || offset >= count) return { jobs: [...jobs.values()], more: answer.has_more };
  }
}

/**
 * The list of the queue page. Use it once per filter, inside a component.
 * @param {Filter} filter
 */
export function jobList(filter) {
  const key = JSON.stringify(filter);
  const before = visited.get(key);
  let count = Math.max(page, before?.jobs.length ?? 0);
  /** @type {Job[] | null} */
  let shown = $state.raw(before?.jobs ?? null);
  let growing = $state(false);
  let waiting = $state(0);
  const range = keepFresh((signal) => loadRange(filter, count, signal), { topics: ['jobs'] });

  $effect(() => {
    const { data } = range;
    if (!data) return;
    untrack(() => {
      const next = growing || !shown ? { shown: data.jobs, waiting: 0 } : merge(shown, data.jobs);
      ({ shown, waiting } = next);
      growing = false;
      visited.set(key, { jobs: shown, more: data.more });
    });
  });
  $effect(() =>
    onEvent('job', (/** @type {Job} */ job) => {
      if (!shown?.some((other) => other.id === job.id)) {
        if (matches(job, filter)) range.reload();
      } else shown = replace(shown, job);
    })
  );
  $effect(() =>
    onEvent('progress', (event) => {
      if (shown) shown = applyProgress(shown, event);
    })
  );
  $effect(() =>
    onEvent('job_gone', (/** @type {{job_id: string}} */ event) => {
      if (shown) shown = shown.filter((job) => job.id !== event.job_id);
    })
  );

  return {
    get jobs() {
      return shown;
    },
    get waiting() {
      return waiting;
    },
    get more() {
      return range.data?.more ?? false;
    },
    get growing() {
      return growing;
    },
    get error() {
      return range.error;
    },
    reload: range.reload,
    showNew() {
      shown = range.data?.jobs ?? shown;
      waiting = 0;
    },
    showMore() {
      count += page;
      growing = true;
      range.reload();
    }
  };
}

/**
 * One job with everything about it. Use it inside a component.
 * @param {string} id
 */
export function oneJob(id) {
  const path = `/jobs/${encodeURIComponent(id)}`;
  const resource = keepFresh((signal) => api.get(path, { signal }));
  const off = [
    onEvent('job', (/** @type {Job} */ job) => {
      if (job.id !== id) return;
      if (resource.data) resource.set({ ...resource.data, ...job });
      resource.reload();
    }),
    onEvent('progress', (event) => {
      if (event.job_id === id && resource.data) resource.set({ ...resource.data, progress: event.progress });
    }),
    onEvent('job_gone', (event) => {
      if (event.job_id === id) resource.reload();
    })
  ];
  onDestroy(() => off.forEach((stop) => stop()));
  return resource;
}

/**
 * @param {string} id
 * @param {'retry' | 'cancel'} action
 * @returns {Promise<Job>}
 */
export function changeJob(id, action) {
  return api.write('POST', `/jobs/${encodeURIComponent(id)}/${action}`);
}
