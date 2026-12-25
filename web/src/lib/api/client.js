import { ApiError } from './errors.js';

const prefix = '/api/v1';

/** Reading is quick. The routes that ask other services name their own limit. */
const readLimit = 20_000;
const writeLimit = 30_000;
/** Longest pause that a page accepts before it reads again after "too many requests". */
const longestPause = 30;

/**
 * @typedef {object} ClientOptions
 * @property {typeof globalThis.fetch} fetch
 * @property {() => string | null} csrf
 * @property {() => void} onLoginRequired the session has ended
 * @property {() => void} onAnswer the server answered, whatever it said
 * @property {() => void} onNoAnswer
 */

/** @typedef {{signal?: AbortSignal, limit?: number}} RequestOptions */

/** @param {ClientOptions} options */
export function createClient(options) {
  /**
   * @param {string} method
   * @param {string} path
   * @param {unknown} body
   * @param {RequestOptions} request
   */
  async function send(method, path, body, { signal, limit = writeLimit }) {
    /** @type {Record<string, string>} */
    const headers = { Accept: 'application/json' };
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const csrf = method === 'GET' ? null : options.csrf();
    if (csrf) headers['X-CSRF-Token'] = csrf;
    const timer = limited(signal, limit);
    try {
      const response = await options.fetch(prefix + path, {
        method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
        signal: timer.signal,
        credentials: 'same-origin',
        cache: 'no-store',
        redirect: 'error',
        referrerPolicy: 'no-referrer'
      });
      const answer = await readBody(response);
      if (isGateway(response.status, answer)) throw new ApiError('offline');
      options.onAnswer();
      return { response, answer };
    } catch (error) {
      if (signal?.aborted) throw new ApiError('left');
      options.onNoAnswer();
      throw error instanceof ApiError ? error : new ApiError('offline');
    } finally {
      timer.stop();
    }
  }

  /**
   * @param {string} method
   * @param {string} path
   * @param {unknown} body
   * @param {RequestOptions} request
   */
  async function call(method, path, body, request) {
    const { response, answer } = await send(method, path, body, request);
    if (response.ok) return answer;
    const error = errorOf(response, answer);
    if (error.status === 401 && path !== '/login') options.onLoginRequired();
    throw error;
  }

  return {
    /**
     * @param {string} path
     * @param {RequestOptions} [request]
     */
    async get(path, request = {}) {
      const withLimit = { limit: readLimit, ...request };
      try {
        return await call('GET', path, undefined, withLimit);
      } catch (error) {
        const seconds = pauseOf(error);
        if (seconds === null) throw error;
        await pause(seconds * 1000, request.signal);
        return call('GET', path, undefined, withLimit);
      }
    },
    /**
     * A write is never repeated by itself: without an answer nobody knows whether it was done.
     * @param {'POST' | 'PUT' | 'PATCH' | 'DELETE'} method
     * @param {string} path
     * @param {unknown} [body]
     * @param {RequestOptions} [request]
     */
    write(method, path, body, request = {}) {
      return call(method, path, body, request);
    }
  };
}

/** @typedef {ReturnType<typeof createClient>} Client */

/**
 * @param {Response} response
 * @returns {Promise<any>} the JSON of the answer; undefined when it is something else
 */
async function readBody(response) {
  if (response.status === 204) return null;
  const text = await response.text();
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}

/**
 * A reverse proxy answers in place of a server that is not there, with a page of its own.
 * @param {number} status
 * @param {unknown} answer
 */
function isGateway(status, answer) {
  return status >= 502 && status <= 504 && answer === undefined;
}

/**
 * @param {Response} response
 * @param {any} answer
 */
function errorOf(response, answer) {
  const error = answer?.error;
  if (typeof error?.code !== 'string') {
    return new ApiError(response.status >= 500 ? 'internal' : 'bad_request', { status: response.status });
  }
  return new ApiError(error.code, {
    status: response.status,
    field: error.field ?? null,
    params: error.params ?? {}
  });
}

/** @param {unknown} error */
function pauseOf(error) {
  if (!(error instanceof ApiError) || error.status !== 429) return null;
  const seconds = Number(error.params.seconds);
  return seconds > 0 && seconds <= longestPause ? seconds : null;
}

/**
 * @param {number} milliseconds
 * @param {AbortSignal} [signal]
 * @returns {Promise<void>}
 */
function pause(milliseconds, signal) {
  return new Promise((resolve, reject) => {
    const leave = () => {
      clearTimeout(timer);
      reject(new ApiError('left'));
    };
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', leave);
      resolve();
    }, milliseconds);
    if (signal?.aborted) leave();
    else signal?.addEventListener('abort', leave, { once: true });
  });
}

/**
 * Joins "the page was left" and "it takes too long". AbortSignal.any is newer than our oldest browsers.
 * @param {AbortSignal | undefined} signal
 * @param {number} limit
 */
function limited(signal, limit) {
  const controller = new AbortController();
  const abort = () => controller.abort();
  const timer = setTimeout(abort, limit);
  if (signal?.aborted) abort();
  signal?.addEventListener('abort', abort, { once: true });
  return {
    signal: controller.signal,
    stop() {
      clearTimeout(timer);
      signal?.removeEventListener('abort', abort);
    }
  };
}
