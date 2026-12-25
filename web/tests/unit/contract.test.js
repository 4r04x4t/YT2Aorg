import { readdirSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { makeChannel, setupMissing } from '../../fake/data.js';
import { example, exampleBody, exampleStream } from '../../fake/fixtures.js';
import { advancePreview } from '../../fake/previews.js';
import { finishRequest } from '../../fake/channels.js';
import { createScenario } from '../../fake/scenarios.js';
import { eventNames } from '../../src/lib/api/events.js';

const folder = new URL('../../../internal/adapters/web/testdata/contract/', import.meta.url);
const names = readdirSync(folder).filter((name) => name.endsWith('.json'));
const now = Date.parse('2026-12-23T12:00:00Z');
const previewId = '9b1f0c2d4e6a8b0c1d2e3f4a5b6c7d8e';
const requestId = '1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f';

/** All jobs of the examples, newest first, as they stand in the lists. */
function exampleJobs() {
  const lists = ['jobs.queue.json', 'jobs.attention.json', 'jobs.history.json'];
  const jobs = lists.flatMap((name) => exampleBody(name).jobs);
  // What only the page of a job knows stands in the examples of these pages.
  const details = names.filter((name) => name.startsWith('jobs.get-')).map(exampleBody);
  return jobs.map((job) => {
    const { live, extras } = details.find(({ id }) => id === job.id) ?? {};
    return { ...job, live, extras };
  });
}

/** A server with the jobs and channels of the examples; its clock stands still. */
function exampleApi(time = now) {
  const api = createScenario('empty', { now: () => time });
  api.jobs = exampleJobs();
  api.nextJob = 9;
  api.channels = [exampleBody('channels.get.json')];
  api.videos = exampleBody('channels.videos.json').videos;
  return api;
}

const putJob = (name) => (api) => {
  const job = exampleBody(name);
  api.jobs = [job, ...api.jobs.filter((other) => other.id !== job.id)];
};

const overview = (name) => (api) => {
  const body = exampleBody(name);
  Object.assign(api, { hold: body.server.hold, telegram: body.server.telegram, cap: body.data_cap });
  api.started = body.server.ready;
  if (!body.server.ready) api.items = setupMissing();
  else if (!body.server.look_up) {
    api.items = [...setupMissing().filter((item) => item.id === 'ytdlp')];
  }
  api.sites = body.notices
    .filter((notice) => notice.code === 'site_paused')
    .map(({ params }) => ({ site: params.site, until: params.time }));
  api.jobs = [...body.running, ...body.recent];
  // The numbers of an overview stand for more jobs than it lists.
  const { active = 0, ...counts } = body.counts ?? {};
  const shown = (state) => api.jobs.filter((job) => job.state === state).length;
  for (const [state, count] of Object.entries(counts)) api.uncounted[state] = count - shown(state);
  api.uncounted.verifying = active - body.running.length;
};

const started = (api) => {
  api.nextPreviewId = previewId;
  const { request } = example('previews.start.json');
  send(api, request);
};

const checked = (times) => (api) => {
  started(api);
  for (let i = 0; i < times; i++) advancePreview(api, api.previews.get(previewId));
};

const readyPreview = (api) => {
  checked(3)(api);
  api.sites = exampleBody('previews.archive.json').pauses;
  // The second video of the example is a stream; the answer of the example lists one new and one existing job.
  const preview = api.previews.get(previewId);
  preview.entries = [
    preview.entries[0],
    { ...preview.entries[1], url: exampleBody('jobs.get-blocked.json').url }
  ];
};

const requested = (address) => (api) => {
  api.nextRequestId = requestId;
  const { request } = example('channels.request.json');
  send(api, { ...request, body: { ...request.body, url: address } });
  finishRequest(api, api.requests.get(requestId));
};

/** What has to happen before the request of an example; everything else needs nothing. */
const arrange = {
  'login.invalid.json': (api) => api.usedLinks.add(example('login.invalid.json').request.body.token),
  'error.rate-limited.json': (api) => (api.readLimit = 5),
  'session.get.json': (api) => (api.language = 'hu'),
  'overview.setup.json': overview('overview.setup.json'),
  'overview.busy.json': overview('overview.busy.json'),
  'overview.held.json': overview('overview.held.json'),
  'overview.lost.json': overview('overview.lost.json'),
  'sites.resume.json': putJob('jobs.get-paused.json'),
  'overview.user.json': (api) => {
    overview('overview.user.json')(api);
    // Somebody else records a stream: the place is taken, but the job is not shown.
    api.jobs.push(exampleBody('jobs.get-recording.json'));
  },
  'routes.none.json': (api) => (api.siteRoutes = []),
  'setup.missing.json': (api) => (api.items = setupMissing()),
  'keys.missing.json': (api) => (api.keys = exampleBody('keys.missing.json')),
  'keys.environment.json': (api) => (api.keys = exampleBody('keys.environment.json')),
  'keys.put-environment.json': (api) => (api.keys = exampleBody('keys.environment.json')),
  'keys.put-not-saved.json': (api) => {
    api.keysNotSaved = { status: 500, body: exampleBody('keys.put-not-saved.json') };
  },
  'previews.start.json': (api) => (api.nextPreviewId = previewId),
  'previews.checking.json': checked(1),
  'previews.ready.json': checked(3),
  'previews.archived.json': (api) => {
    const view = exampleBody('previews.archived.json');
    api.previews.set(view.id, { view, entries: [], answer: null });
  },
  'previews.archive.json': readyPreview,
  'previews.discard.json': started,
  'previews.collection.json': checked(3),
  'previews.queue-limit.json': (api) => {
    checked(3)(api);
    api.queueLimit = 100;
    while (api.jobs.length < 200) api.jobs.push({ ...api.jobs[0] });
  },
  'previews.not-ready.json': (api) => (api.items = setupMissing()),
  'jobs.get-paused.json': putJob('jobs.get-paused.json'),
  'jobs.get-extras-gap.json': putJob('jobs.get-extras-gap.json'),
  'jobs.get-on-hold.json': putJob('jobs.get-on-hold.json'),
  'jobs.get-needs-session.json': putJob('jobs.get-needs-session.json'),
  'jobs.foreign.json': () => {},
  'jobs.retry-replaced.json': (api) => {
    const job = exampleBody('jobs.get-blocked.json');
    api.jobs.push({ ...job, id: '1'.repeat(32), state: 'queued' });
  },
  'jobs.history.json': (api) => {
    const older = { id: '2'.repeat(32), finished_at: '2026-12-23T09:00:00Z' };
    api.jobs.push({ ...exampleBody('jobs.get-done.json'), ...older });
  },
  'channels.request.json': (api) => (api.nextRequestId = requestId),
  'channels.request-done.json': (api) => {
    Object.assign(api, { channels: [], nextChannel: 0 });
    requested('https://www.youtube.com/@example')(api);
  },
  'channels.request-exists.json': (api) => {
    Object.defineProperty(api.channels[0], 'handle', { value: 'https://www.youtube.com/@example' });
    requested('https://www.youtube.com/@example')(api);
  },
  'channels.request-failed.json': requested('https://www.youtube.com/@robot'),
  'channels.interval.json': (api) => (api.channels[0].owner = { id: 123456789, local: false })
};

/** Examples whose rejection of the keys or values depends on a made-up answer of another service. */
const swap = {
  'keys.put-rejected.json': (body) => ({ ...body, access_key: 'REJECTED0000' }),
  'keys.put-unknown.json': (body) => ({ ...body, access_key: 'UNKNOWN00000' })
};

function send(api, { method, path, body }, name) {
  const [cookie] = api.sessions.keys();
  const headers = { cookie: `yt2aorg_5eed0001=${cookie}` };
  if (name !== 'error.csrf.json') headers['x-csrf-token'] = api.sessions.get(cookie)?.csrf;
  return api.request({ method, url: path, headers, body: swap[name] ? swap[name](body) : body });
}

function logIn(api) {
  api.request({ method: 'POST', url: '/api/v1/login', body: { token: 'good' } });
}

/** Leaves out the values that no server can repeat. */
function steady(name, body) {
  if (name === 'session.get.json') {
    const { csrf: _csrf, expires_at: _expires, sessions: _sessions, ...rest } = body;
    return rest;
  }
  if (name !== 'channels.request-done.json') return body;
  // The example adds a channel now that was created three days ago.
  const { created_at: _created, ...channel } = body.channel;
  return { ...body, channel };
}

describe('the fake server answers as the contract says', () => {
  it.each(names)('%s', (name) => {
    const { role, request, response } = example(name);
    const later = name === 'setup.check.json' ? 20_000 : 0;
    const expired = name === 'previews.expired.json' ? 0 : later;
    let clock = now + expired;
    const api = exampleApi();
    api.now = () => clock;
    api.role = role === 'user' ? 'user' : 'admin';
    if (role !== 'none') logIn(api);
    if (name === 'previews.expired.json') {
      checked(3)(api);
      clock += 16 * 60_000;
    }
    arrange[name]?.(api);
    const answer = send(api, request, name);
    expect(answer.status).toBe(response.status);
    expect(steady(name, answer.body)).toEqual(steady(name, response.body));
    for (const header of ['Location', 'Retry-After']) {
      expect(answer.headers?.[header]).toBe(response.headers[header]);
    }
  });

  it('covers every request that needs preparation', () => {
    expect(Object.keys(arrange).filter((name) => !names.includes(name))).toEqual([]);
  });
});

describe('the event stream of the contract', () => {
  it('has only events that the page knows, each with JSON', () => {
    const events = [...exampleStream().matchAll(/^event: (\w+)\ndata: (.*)$/gm)];
    expect(events.length).toBeGreaterThan(5);
    for (const [, name, data] of events) {
      expect(eventNames).toContain(name);
      expect(() => JSON.parse(data)).not.toThrow();
    }
  });
});

it('makes channels with the fields of the contract', () => {
  expect(Object.keys(makeChannel(now, 5))).toEqual(Object.keys(exampleBody('channels.get.json')));
});
