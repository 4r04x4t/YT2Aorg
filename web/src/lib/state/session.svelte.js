import { createClient } from '../api/client.js';
import { ApiError, asApiError } from '../api/errors.js';
import { isLanguage } from '../i18n.js';
import { chooseLanguage, language } from '../language.svelte.js';
import { navigate } from '../location.svelte.js';

/** @typedef {import('../api/types.js').Session} Session */
/** @typedef {'ended' | 'logged_out' | null} Farewell why the login page is shown */

/** @type {Session | null} */
let data = $state.raw(null);
/** @type {Farewell} */
let farewell = $state(null);
/** The build of the page that is open; a different one on the server means an update. */
let build = '';
/** Grows when a session ends, so that a late answer cannot bring it back. */
let ended = 0;
/** The event stream may bring the news before the answer to the request does. */
let leaving = false;

/** @type {Set<() => void>} */
const cleaners = new Set();
/** @type {{answer: () => void, silence: () => void}} */
const network = { answer: () => {}, silence: () => {} };

export const session = {
  get data() {
    return data;
  },
  get isAdmin() {
    return data?.user.role === 'admin';
  },
  get farewell() {
    return farewell;
  },
  get build() {
    return build;
  }
};

export const api = createClient({
  fetch: (input, init) => window.fetch(input, init),
  csrf: () => data?.csrf ?? null,
  onLoginRequired: () => endSession('ended'),
  onAnswer: () => network.answer(),
  onNoAnswer: () => network.silence()
});

/**
 * The connection wants to know when requests are answered and when not.
 * @param {() => void} answer
 * @param {() => void} silence
 */
export function watchNetwork(answer, silence) {
  Object.assign(network, { answer, silence });
}

/**
 * Whoever keeps data of the server in memory forgets it with the session.
 * @param {() => void} clean
 */
export function onSessionEnd(clean) {
  cleaners.add(clean);
}

/** Loads the session again. @throws {import('../api/errors.js').ApiError} */
export async function loadSession() {
  const before = ended;
  /** @type {Session} */
  const answer = await api.get('/session', { limit: 10_000 });
  // Before the first page is shown, so that it does not change under the eyes of the reader.
  if (data === null) await settleLanguage(answer);
  if (before !== ended) throw new ApiError('left');
  const first = data === null;
  data = answer;
  // Kept over a new login in the same tab, because the page itself is still the old one.
  build ||= answer.build;
  if (first) {
    farewell = null;
    if (answer.language !== language.current) sendLanguage();
  }
  return answer;
}

/**
 * A choice in this browser wins over an older one, and the server learns it.
 * @param {Session} answer
 */
async function settleLanguage(answer) {
  if (!language.chosen && isLanguage(answer.language)) await chooseLanguage(answer.language);
}

/** The page has changed already; a server that did not hear it gets it with the next login. */
export async function sendLanguage() {
  if (!data) return;
  try {
    await api.write('PUT', '/session/language', { language: language.current });
  } catch (error) {
    if (asApiError(error).code === 'internal') throw error;
  }
}

/** @param {Farewell} reason */
export function endSession(reason) {
  if (data === null) return;
  ended += 1;
  data = null;
  farewell = leaving ? 'logged_out' : reason;
  leaving = false;
  for (const clean of cleaners) clean();
  navigate('/login', { replace: true });
}

/** Asks for the session of an earlier visit. @returns {Promise<'ok' | 'none' | 'offline'>} */
export async function resumeSession() {
  try {
    await loadSession();
    return 'ok';
  } catch (error) {
    return asApiError(error).status === 401 ? 'none' : 'offline';
  }
}

/** @param {'/session' | '/sessions'} which this browser, or all of them */
export async function logOut(which) {
  leaving = true;
  try {
    await api.write('DELETE', which);
    endSession('logged_out');
  } finally {
    leaving = false;
  }
}
