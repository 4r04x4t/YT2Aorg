import { announce } from '../announce.svelte.js';
import { asApiError } from '../api/errors.js';
import { createConnection } from '../api/events.js';
import { t } from '../language.svelte.js';
import { api, endSession, loadSession, onSessionEnd, session, watchNetwork } from './session.svelte.js';

/** @typedef {import('../api/types.js').Overview} Overview */
/** @typedef {import('../api/types.js').ServerState} ServerState */
/** @typedef {import('../api/events.js').Mode} Mode */

/** @type {Overview | null} */
let overview = $state.raw(null);
/** @type {ServerState | null} */
let server = $state.raw(null);
/** @type {Mode} */
let mode = $state('connecting');
let updated = $state(false);
/** Grows whenever everything on the page has to be loaded again. */
let round = $state(0);

/** @type {Map<string, Set<(data: any) => void>>} */
const listeners = new Map();

export const status = {
  get overview() {
    return overview;
  },
  /** The state of the server, also on pages without the overview. */
  get server() {
    return server;
  },
  get ready() {
    return server?.ready ?? true;
  },
  get mode() {
    return mode;
  },
  get offline() {
    return mode === 'offline';
  },
  get updated() {
    return updated;
  },
  get round() {
    return round;
  }
};

/**
 * @param {string} name
 * @param {(data: any) => void} listener
 * @returns {() => void}
 */
export function onEvent(name, listener) {
  const all = listeners.get(name) ?? new Set();
  listeners.set(name, all.add(listener));
  return () => all.delete(listener);
}

const connection = createConnection({
  open: () => new EventSource('/api/v1/events'),
  async ping() {
    try {
      const answer = await loadSession();
      if (answer.build !== session.build) updated = true;
      return 'ok';
    } catch (error) {
      const { status: code } = asApiError(error);
      return code === 401 ? 'logged_out' : code === 0 ? 'no_answer' : 'ok';
    }
  },
  page: {
    hidden: () => document.hidden,
    listen(changed) {
      document.addEventListener('visibilitychange', changed);
      window.addEventListener('online', retry);
      return () => {
        document.removeEventListener('visibilitychange', changed);
        window.removeEventListener('online', retry);
      };
    }
  },
  onMode(next) {
    if (next === 'offline') announce(t('web.conn.offline.title'));
    mode = next;
  },
  onEvent(name, data) {
    if (name === 'hello' && data.build !== session.build) updated = true;
    if (name === 'server') server = data;
    for (const listener of listeners.get(name) ?? []) listener(data);
  },
  onReload: () => (round += 1),
  onBack: () => announce(t('web.conn.back')),
  onLoggedOut: () => endSession('ended')
});

function retry() {
  connection.retryNow();
}

watchNetwork(
  () => connection.answered(),
  () => connection.suspect()
);

onSessionEnd(() => {
  connection.stop();
  overview = null;
  server = null;
  updated = false;
});

/** Call it once after a login. */
export function startConnection() {
  connection.start();
}

/** @param {AbortSignal} [signal] */
export async function loadOverview(signal) {
  /** @type {Overview} */
  const answer = await api.get('/overview', { signal });
  overview = answer;
  server = answer.server;
  return answer;
}
