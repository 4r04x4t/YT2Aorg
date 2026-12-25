import { ApiError, asApiError } from '../api/errors.js';
import { onEvent, status } from './server.svelte.js';
import { api, onSessionEnd } from './session.svelte.js';

/** @typedef {import('../api/types.js').Preview} Preview */
/** @typedef {import('../api/types.js').ArchiveResult} ArchiveResult */
/** @typedef {'form' | 'checking' | 'ready' | 'archived' | 'result'} Step */

/** What the user typed and where the work stands. It outlives the page: a long list takes minutes. */
let text = $state('');
/** @type {Preview | null} */
let preview = $state.raw(null);
/** @type {ArchiveResult | null} */
let result = $state.raw(null);
/** @type {ApiError | null} */
let error = $state.raw(null);
let busy = $state(false);

const storageKey = 'yt2aorg-add';
const mostKept = 100_000;
/** Only the first visit of the page after it was loaded takes up what was there before. */
let takenUp = false;

/** Keeps the links and the open preview for as long as the tab, so that loading the page again loses nothing. */
function keep() {
  try {
    const now = { id: result ? null : (preview?.id ?? null), text: text.length > mostKept ? '' : text };
    if (now.id || now.text) globalThis.sessionStorage.setItem(storageKey, JSON.stringify(now));
    else globalThis.sessionStorage.removeItem(storageKey);
  } catch {
    // A browser without storage works, too; only a reload starts from the beginning.
  }
}

/** @returns {{id?: string | null, text?: string}} */
function kept() {
  try {
    return JSON.parse(globalThis.sessionStorage.getItem(storageKey) ?? '{}') ?? {};
  } catch {
    return {};
  }
}

const step = $derived.by(() => {
  /** @type {Step} */
  let now = 'form';
  if (result) now = 'result';
  else if (preview && preview.state !== 'empty' && preview.state !== 'interrupted') now = preview.state;
  return now;
});

export const adding = {
  get text() {
    return text;
  },
  set text(value) {
    text = value;
    keep();
  },
  get preview() {
    return preview;
  },
  get result() {
    return result;
  },
  get error() {
    return error;
  },
  get busy() {
    return busy;
  },
  get step() {
    return step;
  }
};

const path = () => `/previews/${encodeURIComponent(preview?.id ?? '')}`;

function forget() {
  preview = null;
  result = null;
  error = null;
  keep();
}

onSessionEnd(() => {
  text = '';
  busy = false;
  forget();
});

/** Shows the preview that was open before the page was loaded again, if it still exists. */
export async function takeUp() {
  if (takenUp || preview || result || busy) return;
  takenUp = true;
  const { id, text: typed } = kept();
  if (typed && !text) text = typed;
  if (!id) return;
  try {
    const found = await api.get(`/previews/${encodeURIComponent(id)}`);
    // With all videos archived already there is nothing left to go on with.
    const over = ['interrupted', 'archived'].includes(found.state);
    if (!preview && !result && !busy && !over) preview = found;
  } catch {
    keep(); // It has ended; the links are in the field again.
  }
}

/** @param {Preview} next */
function take(next) {
  if (next.id !== preview?.id || result) return;
  if (next.state === 'interrupted') return expire();
  preview = next;
  return undefined;
}

function expire() {
  preview = null;
  error = new ApiError('preview_expired');
  keep();
}

onEvent('preview', take);

/** @param {() => Promise<void>} work */
async function run(work) {
  if (busy) return;
  busy = true;
  error = null;
  try {
    await work();
  } catch (cause) {
    const problem = asApiError(cause);
    if (['not_found', 'preview_expired'].includes(problem.code)) expire();
    else error = problem;
  }
  busy = false;
}

export function check() {
  return run(async () => {
    preview = null;
    preview = await api.write('POST', '/previews', { text });
    keep();
  });
}

/** Asks how far the server is; events say it too, as long as they arrive. */
export async function follow() {
  if (!preview || result || busy || status.offline) return;
  try {
    take(await api.get(path()));
  } catch (cause) {
    if (asApiError(cause).status === 404) expire();
  }
}

/** Ends the lookup or throws the preview away. The links stay in the field. */
export async function discard() {
  const gone = path();
  forget();
  try {
    await api.write('DELETE', gone);
  } catch {
    // The server forgets it by itself after some minutes.
  }
}

/** @param {{collection: string | null, streams: string, comments?: string, chat?: string}} choice */
export function archive(choice) {
  return run(async () => {
    result = await api.write('POST', `${path()}/archive`, choice);
    text = '';
    keep();
  });
}

export function startAgain() {
  forget();
}
