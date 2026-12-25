import { ApiError, asApiError } from '../api/errors.js';
import { onEvent, status } from './server.svelte.js';
import { api, onSessionEnd } from './session.svelte.js';

/** @typedef {import('../api/types.js').ChannelRequest} ChannelRequest */
/** @typedef {import('../api/types.js').ChannelSettings} ChannelSettings */
/** @typedef {import('../api/types.js').Channel} Channel */

/** The addition that is under way. Finding a channel takes minutes, so it outlives the page. */
/** @type {ChannelRequest | null} */
let request = $state.raw(null);
/** Derived, so that a new answer with the same state does not wake up whoever waits for the end. */
const looking = $derived.by(() => request?.state === 'checking');

export const addition = {
  get request() {
    return request;
  },
  get looking() {
    return looking;
  }
};

onSessionEnd(() => (request = null));

onEvent('channel_request', (/** @type {ChannelRequest} */ next) => {
  if (next.id === request?.id) request = next;
});

/** @param {ChannelSettings & {url: string}} options */
export async function requestChannel(options) {
  request = null;
  request = await api.write('POST', '/channel-requests', options);
}

export async function followRequest() {
  if (!request || request.state !== 'checking' || status.offline) return;
  try {
    request = await api.get(`/channel-requests/${encodeURIComponent(request.id)}`);
  } catch (cause) {
    if (asApiError(cause).status === 404) request = null;
  }
}

/** @returns {ChannelRequest | null} what became of it; asking ends it */
export function takeOutcome() {
  if (!request || request.state === 'checking') return null;
  const outcome = request;
  request = null;
  return outcome;
}

/** @param {ChannelRequest} outcome */
export function failureOf({ error }) {
  return new ApiError(error?.code ?? 'internal', {
    field: error?.field ?? null,
    params: error?.params ?? {}
  });
}

/** @param {string} id */
export const channelPath = (id) => `/channels/${encodeURIComponent(id)}`;

/** A sentence for the next page, such as "The channel is no longer watched." */
let message = $state('');

/** @param {string} text */
export function leaveMessage(text) {
  message = text;
}

export function takeMessage() {
  const text = message;
  message = '';
  return text;
}
