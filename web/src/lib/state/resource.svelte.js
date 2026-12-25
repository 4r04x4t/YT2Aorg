import { onDestroy, untrack } from 'svelte';
import { asApiError } from '../api/errors.js';
import { onEvent, status } from './server.svelte.js';

/** @typedef {import('../api/errors.js').ApiError} ApiError */

const usual = 30_000;
const polling = 5000;

/**
 * Loads something when a component appears, keeps it fresh while the page is looked at, and stops with
 * the component. One request at a time; a wish that comes meanwhile is fulfilled afterwards.
 * @template T
 * @param {(signal: AbortSignal) => Promise<T>} load
 * @param {{every?: number, topics?: string[]}} [options] topics: events "refresh" that concern this
 */
export function keepFresh(load, { every = usual, topics = [] } = {}) {
  /** @type {T | null} */
  let data = $state.raw(null);
  /** @type {ApiError | null} */
  let error = $state.raw(null);
  /** @type {AbortController | null} */
  let running = null;
  let again = false;
  let gone = false;

  async function reload() {
    if (gone) return;
    if (running) {
      again = true;
      return;
    }
    const controller = new AbortController();
    running = controller;
    try {
      const answer = await load(controller.signal);
      if (!gone) [data, error] = [answer, null];
    } catch (cause) {
      const problem = asApiError(cause);
      if (problem.code !== 'left') error = problem;
    }
    running = null;
    if (again) {
      again = false;
      await reload();
    }
  }

  $effect(() => {
    void status.round;
    untrack(reload);
  });
  $effect(() => {
    const pause = status.mode === 'polling' ? Math.min(every, polling) : every;
    const timer = setInterval(() => {
      if (!document.hidden && !status.offline) reload();
    }, pause);
    return () => clearInterval(timer);
  });
  $effect(() =>
    onEvent('refresh', (/** @type {{topics: string[]}} */ event) => {
      if (event.topics.some((topic) => topics.includes(topic))) reload();
    })
  );
  onDestroy(() => {
    gone = true;
    running?.abort();
  });

  return {
    get data() {
      return data;
    },
    get error() {
      return error;
    },
    reload,
    /** @param {T} next an answer that came another way, such as an event or the result of an action */
    set(next) {
      data = next;
      error = null;
    }
  };
}
