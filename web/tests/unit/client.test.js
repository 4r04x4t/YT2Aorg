import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createClient } from '../../src/lib/api/client.js';

function json(status, body, headers = {}) {
  return new Response(body === null ? null : JSON.stringify(body), { status, headers });
}

function failure(status, code, params = {}, field = null) {
  return json(status, { error: { code, field, params } });
}

function setup(...answers) {
  const calls = { requests: [], login: 0, answers: 0, none: 0 };
  const client = createClient({
    async fetch(url, init) {
      calls.requests.push({ url, ...init });
      const answer = answers.length > 1 ? answers.shift() : answers[0];
      return typeof answer === 'function' ? answer(init) : answer.clone();
    },
    csrf: () => 'the-csrf-value',
    onLoginRequired: () => (calls.login += 1),
    onAnswer: () => (calls.answers += 1),
    onNoAnswer: () => (calls.none += 1)
  });
  return { client, calls };
}

/** A server that never answers, but notices when the browser gives up. */
function silence(init) {
  return new Promise((_resolve, reject) => {
    init.signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')));
  });
}

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe('writing', () => {
  it('sends JSON with the CSRF value and without credentials for other places', async () => {
    const { client, calls } = setup(json(200, { ok: true }));
    expect(await client.write('POST', '/previews', { text: 'x' })).toEqual({ ok: true });
    const [request] = calls.requests;
    expect(request.url).toBe('/api/v1/previews');
    expect(request.headers['X-CSRF-Token']).toBe('the-csrf-value');
    expect(request.headers['Content-Type']).toBe('application/json');
    expect(request.body).toBe('{"text":"x"}');
    expect(request.credentials).toBe('same-origin');
    expect(request.redirect).toBe('error');
  });

  it('sends no body and no type for a button', async () => {
    const { client, calls } = setup(json(204, null));
    expect(await client.write('DELETE', '/session')).toBe(null);
    expect(calls.requests[0].body).toBe(undefined);
    expect(calls.requests[0].headers['Content-Type']).toBe(undefined);
  });

  it('is not repeated, whatever happens', async () => {
    const limited = setup(failure(429, 'rate_limited', { seconds: 1 }));
    await expect(limited.client.write('POST', '/x')).rejects.toMatchObject({ code: 'rate_limited' });
    expect(limited.calls.requests).toHaveLength(1);
    const broken = setup(() => Promise.reject(new TypeError('network')));
    await expect(broken.client.write('POST', '/x')).rejects.toMatchObject({ code: 'offline' });
    expect(broken.calls.requests).toHaveLength(1);
    expect(broken.calls.none).toBe(1);
  });
});

describe('reading', () => {
  it('sends no CSRF value', async () => {
    const { client, calls } = setup(json(200, {}));
    await client.get('/overview');
    expect(calls.requests[0].headers).toEqual({ Accept: 'application/json' });
  });

  it('waits as long as the server asks, then reads once more', async () => {
    const { client, calls } = setup(failure(429, 'rate_limited', { seconds: 5 }), json(200, { jobs: [] }));
    const answer = client.get('/jobs');
    await vi.advanceTimersByTimeAsync(4900);
    expect(calls.requests).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(100);
    expect(await answer).toEqual({ jobs: [] });
    expect(calls.requests).toHaveLength(2);
  });

  it('does not wait for minutes', async () => {
    const { client } = setup(failure(429, 'rate_limited', { seconds: 600 }));
    await expect(client.get('/jobs')).rejects.toMatchObject({
      code: 'rate_limited',
      params: { seconds: 600 }
    });
  });

  it('gives up after its time limit and says that nobody answered', async () => {
    const { client, calls } = setup(silence);
    const answer = expect(client.get('/jobs', { limit: 1000 })).rejects.toMatchObject({ code: 'offline' });
    await vi.advanceTimersByTimeAsync(1000);
    await answer;
    expect(calls.none).toBe(1);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('stops when the page is left, also while it waits', async () => {
    const { client, calls } = setup(silence);
    const controller = new AbortController();
    const answer = expect(client.get('/jobs', { signal: controller.signal })).rejects.toMatchObject({
      code: 'left'
    });
    controller.abort();
    await answer;
    expect(calls.none).toBe(0);

    const limited = setup(failure(429, 'rate_limited', { seconds: 5 }), json(200, {}));
    const second = new AbortController();
    const waiting = expect(limited.client.get('/jobs', { signal: second.signal })).rejects.toMatchObject({
      code: 'left'
    });
    await vi.advanceTimersByTimeAsync(1000);
    second.abort();
    await waiting;
    await vi.advanceTimersByTimeAsync(10_000);
    expect(limited.calls.requests).toHaveLength(1);
  });
});

describe('answers', () => {
  it('leads to the login page when the session has ended', async () => {
    const { client, calls } = setup(failure(401, 'login_required'));
    await expect(client.get('/jobs')).rejects.toMatchObject({ code: 'login_required', status: 401 });
    expect(calls.login).toBe(1);
  });

  it('does not take a refused login link for an ended session', async () => {
    const { client, calls } = setup(failure(401, 'login_link_invalid'));
    await expect(client.write('POST', '/login', { token: 'x' })).rejects.toMatchObject({
      code: 'login_link_invalid'
    });
    expect(calls.login).toBe(0);
  });

  it('keeps the field and the values of an error', async () => {
    const { client } = setup(failure(422, 'channel_interval', { minutes: 5 }, 'interval_seconds'));
    await expect(client.write('PATCH', '/channels/x', {})).rejects.toMatchObject({
      code: 'channel_interval',
      field: 'interval_seconds',
      params: { minutes: 5 }
    });
  });

  it('takes the page of a reverse proxy without a server for no answer', async () => {
    const { client, calls } = setup(new Response('<h1>Bad gateway</h1>', { status: 502 }));
    await expect(client.get('/jobs')).rejects.toMatchObject({ code: 'offline' });
    expect(calls).toMatchObject({ none: 1, answers: 0 });
  });

  it('does not take "not ready" of the server for a missing server', async () => {
    const { client, calls } = setup(failure(503, 'not_ready'));
    await expect(client.write('POST', '/previews', {})).rejects.toMatchObject({ code: 'not_ready' });
    expect(calls).toMatchObject({ none: 0, answers: 1 });
  });

  it('survives answers without a code', async () => {
    const crash = setup(new Response('oops', { status: 500 }));
    await expect(crash.client.get('/jobs')).rejects.toMatchObject({ code: 'internal' });
    const host = setup(new Response('wrong host', { status: 421 }));
    await expect(host.client.get('/jobs')).rejects.toMatchObject({ code: 'bad_request' });
  });
});
