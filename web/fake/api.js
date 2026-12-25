// The API of the server without network: rules and a little state. server.js puts HTTP around it.
import { createHmac, randomBytes } from 'node:crypto';
import {
  changeChannel,
  channelVideos,
  listChannels,
  pauseChannel,
  removeChannel,
  requestChannel
} from './channels.js';
import { isActive, iso, settleJob } from './data.js';
import { exampleBody } from './fixtures.js';
import { archivePreview, startPreview } from './previews.js';
import { fail, nothing, ok } from './respond.js';

const cookieName = 'yt2aorg_5eed0001';
const views = {
  queue: ['queued', 'leased', 'downloading', 'uploading', 'verifying'],
  attention: ['blocked', 'failed', 'needs_session'],
  history: ['done', 'failed', 'skipped', 'cancelled']
};
const adminRoutes = /^\/(setup|settings|sites|routes)(\/|$)/;
const keyForm = /^[A-Za-z0-9._~+/=-]{8,128}$/;

/** What runs comes first, then what waits, the oldest at the front. */
const nextFirst = (jobs) => [...jobs.filter(isActive), ...jobs.filter((job) => !isActive(job)).toReversed()];

/** What ended last comes first, whenever it was added. */
const lastEnded = (jobs) =>
  jobs.toSorted((a, b) => Date.parse(b.finished_at ?? 0) - Date.parse(a.finished_at ?? 0));

export class FakeApi {
  /** @param {{now?: () => number}} [options] */
  constructor({ now = Date.now } = {}) {
    this.now = now;
    this.startedAt = now() - 4 * 3600 * 1000;
    this.role = 'admin';
    this.language = null;
    this.defaultCollection = null;
    this.queueLimit = 100;
    this.telegram = false;
    this.places = { video: 1, live: 1 };
    this.version = '0.3.0';
    this.build = '5eed5eed5eed5eed';
    this.session = exampleBody('session.get.json');
    this.settings = exampleBody('settings.get.json');
    this.sessions = new Map();
    this.usedLinks = new Set(['used']);
    this.items = [];
    /** The queue starts when the setup is complete, and does not stop when a part goes away later. */
    this.started = false;
    /** Sites that asked for a bot check: {site, until}. */
    this.sites = [];
    this.keys = exampleBody('keys.accepted.json');
    /** Routes to the video sites, as the server lists them. */
    this.siteRoutes = exampleBody('routes.get.json').routes;
    this.hold = null;
    this.disk = exampleBody('overview.busy.json').disk;
    this.cap = null;
    this.jobs = [];
    this.nextJob = 0;
    this.channels = [];
    this.nextChannel = 1;
    this.videos = null;
    this.previews = new Map();
    this.requests = new Map();
    /** Codes that every write fails with, one after the other. */
    this.failures = [];
    this.readLimit = null;
    /** Jobs that only count, for numbers without hundreds of objects. */
    this.uncounted = {};
    this.streamAllowed = true;
    this.listeners = new Set();
  }

  owner() {
    return this.role === 'admin' ? { id: 0, local: true } : { id: 123456789, local: false };
  }

  canLookUp() {
    return this.items.every((item) => item.id !== 'ytdlp' || item.state === 'ready');
  }

  complete() {
    return this.items.every((item) => !item.required || item.state !== 'missing');
  }

  ready() {
    this.started ||= this.complete();
    return this.started;
  }

  // Events

  /** @param {(name: string, data: unknown) => void} listener @returns {() => void} */
  subscribe(listener) {
    this.listeners.add(listener);
    listener('hello', { version: this.version, build: this.build, time: iso(this.now()) });
    return () => this.listeners.delete(listener);
  }

  emit(name, data) {
    for (const listener of [...this.listeners]) listener(name, data);
  }

  changed(job) {
    job.updated_at = iso(this.now());
    this.emit('job', this.jobView(settleJob(job)));
  }

  serverChanged() {
    this.emit('server', this.serverView());
  }

  // Requests

  /**
   * @param {{method: string, url: string, headers?: Record<string, string>, body?: unknown}} request
   * @returns {{status: number, headers: Record<string, string>, body: any}}
   */
  request({ method, url, headers = {}, body = null }) {
    const { pathname, searchParams } = new URL(url, 'http://127.0.0.1');
    const path = pathname.replace('/api/v1', '');
    if (method === 'POST' && path === '/login') return this.login(body);
    const session = this.sessions.get(this.cookieOf(headers));
    if (!session) return fail(401, 'login_required');
    if (method === 'GET' && this.readLimit) {
      return fail(429, 'rate_limited', null, { seconds: this.readLimit });
    }
    if (method !== 'GET' && headers['x-csrf-token'] !== session.csrf) return fail(403, 'csrf');
    if (this.role === 'user' && adminRoutes.test(path)) return fail(403, 'admin_only');
    if (method !== 'GET' && this.failures.length && !path.startsWith('/session')) return this.nextFailure();
    const answer = this.route(method, path, searchParams, body, session);
    return { headers: {}, ...answer };
  }

  nextFailure() {
    const [status, code, params] = this.failures.shift();
    this.failures.push([status, code, params]);
    return fail(status, code, null, params);
  }

  cookieOf(headers) {
    const pairs = (headers.cookie ?? '').split(/;\s*/).map((pair) => pair.split('='));
    return pairs.find(([name]) => name === cookieName)?.[1] ?? '';
  }

  route(method, path, query, body, session) {
    const [, first, id, action] = path.split('/');
    const key = `${method} /${first}`;
    /** @type {Record<string, () => any>} */
    const routes = {
      'GET /session': () => ok(this.sessionView(session)),
      'PUT /session': () => this.setLanguage(body),
      'DELETE /session': () => this.logout([session]),
      'DELETE /sessions': () => this.logout([...this.sessions.values()]),
      'GET /overview': () => ok(this.overview()),
      'GET /setup': () => ok(this.setupView()),
      'POST /setup': () => ok(this.setupView()),
      'POST /sites': () => this.resumeSite(body?.site),
      'GET /routes': () => ok({ routes: this.siteRoutes }),
      'POST /routes': () => this.changeRoute(id, action),
      'GET /settings': () => ok(id ? this.keys : this.settings),
      'PUT /settings': () => this.setKeys(body),
      'POST /previews': () => (action ? archivePreview(this, id, body) : startPreview(this, body)),
      'GET /previews': () => this.found(this.previews.get(id)?.view),
      'DELETE /previews': () => (this.previews.delete(id), nothing()),
      'GET /jobs': () => (id ? this.getJob(id) : this.listJobs(query)),
      'POST /jobs': () =>
        this.withJob(id, (job) => (action === 'retry' ? this.retry(job) : this.cancel(job))),
      'GET /channels': () => (id ? this.getChannel(id, action) : listChannels(this, query)),
      'PATCH /channels': () => this.withChannel(id, (channel) => changeChannel(this, channel, body)),
      'POST /channels': () => this.withChannel(id, (channel) => pauseChannel(channel, action === 'pause')),
      'DELETE /channels': () => this.withChannel(id, (channel) => removeChannel(this, channel)),
      'POST /channel-requests': () => requestChannel(this, body),
      'GET /channel-requests': () => this.found(this.requests.get(id)?.view)
    };
    return routes[key]?.() ?? fail(404, 'not_found');
  }

  found(body) {
    return body ? ok(body) : fail(404, 'not_found');
  }

  // Login

  login(body) {
    const token = body?.token;
    const valid = token === 'good' || /^[\w-]{43}$/.test(token ?? '');
    if (!valid || this.usedLinks.has(token)) return fail(401, 'login_link_invalid');
    if (token !== 'good') this.usedLinks.add(token);
    const cookie = randomBytes(32).toString('base64url');
    const csrf = createHmac('sha256', cookie).update('yt2aorg csrf').digest('base64url');
    this.sessions.set(cookie, { cookie, csrf });
    const attributes = 'Path=/; HttpOnly; SameSite=Strict; Max-Age=2592000';
    return { status: 204, headers: { 'Set-Cookie': `${cookieName}=${cookie}; ${attributes}` }, body: null };
  }

  logout(sessions) {
    for (const { cookie } of sessions) this.sessions.delete(cookie);
    this.emit('bye', { reason: 'logged_out' });
    return nothing();
  }

  sessionView(session) {
    const user = { ...this.owner(), role: this.role };
    return {
      ...this.session,
      user,
      csrf: session.csrf,
      language: this.language,
      sessions: this.sessions.size,
      version: this.version,
      build: this.build,
      default_collection: this.defaultCollection,
      limits: {
        ...this.session.limits,
        queued_jobs: this.queueLimit,
        channel_interval_seconds: this.role === 'user' ? 300 : 0
      }
    };
  }

  setLanguage(body) {
    if (!['en', 'hu'].includes(body?.language)) return fail(400, 'bad_request', 'language');
    this.language = body.language;
    return nothing();
  }

  // Overview, setup and keys

  serverView() {
    const busy = (kind) => this.jobs.filter((job) => job.kind === kind && isActive(job)).length;
    const ready = this.ready();
    return {
      version: this.version,
      started_at: iso(this.startedAt),
      time: iso(this.now()),
      ready,
      look_up: this.canLookUp(),
      queue: !ready ? 'paused' : this.hold ? 'held' : 'running',
      hold: ready ? this.hold : null,
      telegram: this.telegram,
      workers: {
        video: { busy: busy('video'), total: this.places.video },
        live: { busy: busy('live'), total: this.places.live }
      }
    };
  }

  overview() {
    const admin = this.role === 'admin';
    const jobs = this.ownJobs();
    const count = (...states) =>
      jobs.filter((job) => states.includes(job.state)).length +
      states.reduce((sum, state) => sum + (this.uncounted[state] ?? 0), 0);
    return {
      server: this.serverView(),
      notices: this.notices(count('blocked', 'failed'), count('needs_session')),
      disk: admin ? this.disk : null,
      data_cap: admin ? this.cap : null,
      counts: admin
        ? {
            queued: count('queued'),
            active: count('leased', 'downloading', 'uploading', 'verifying'),
            blocked: count('blocked'),
            needs_session: count('needs_session'),
            failed: count('failed'),
            done: count('done'),
            skipped: count('skipped'),
            cancelled: count('cancelled')
          }
        : null,
      running: jobs
        .filter(isActive)
        .slice(0, 20)
        .map((job) => this.jobView(job)),
      recent: lastEnded(jobs.filter((job) => job.state === 'done'))
        .slice(0, 5)
        .map((job) => this.jobView(job))
    };
  }

  /** What the jobs of somebody need. */
  jobNotices(notice, stopped, logins) {
    const jobs = this.ownJobs().filter((job) => ['blocked', 'failed'].includes(job.state) && job.problem);
    const reasons = [...new Set(jobs.map((job) => job.problem.key))];
    const blocked = [];
    if (logins) blocked.push(notice('needs_session', 'warning', {}, logins));
    if (stopped) blocked.push(notice('blocked', 'warning', reasons.length ? { reasons } : {}, stopped));
    return [...blocked, ...this.waitingNotices(notice)];
  }

  /** What holds the whole queue. */
  holdNotices(notice) {
    if (!this.ready()) return [notice('setup', 'error')];
    if (!this.hold) return [];
    const refused = this.jobs.find((job) => job.problem?.key === 'archive_spam');
    return [notice(this.hold, 'error', this.hold === 'archive_spam' ? { name: refused?.id ?? '' } : {})];
  }

  notices(stopped, logins) {
    const notice = (code, severity, params = {}, count = null) => ({ code, severity, count, params });
    const ofJobs = this.jobNotices(notice, stopped, logins);
    if (this.role === 'user') return ofJobs;
    const list = this.holdNotices(notice);
    if (this.ready() && !this.complete()) list.push(notice('part_missing', 'error'));
    const used = this.cap ? this.cap.used_bytes / this.cap.limit_bytes : 0;
    if (used >= 1) list.push(notice('cap_full', 'error', { time: this.cap.resets_at }));
    if (this.disk.free_bytes < 2 * this.disk.reserve_bytes) {
      list.push(notice('disk_low', 'warning', { bytes: this.disk.free_bytes }));
    }
    if (used >= 0.8 && used < 1) list.push(notice('cap_near', 'warning', { time: this.cap.resets_at }));
    list.push(
      ...this.sites.map(({ site, until }) => notice('site_paused', 'warning', { site, time: until }))
    );
    list.push(...ofJobs);
    if (this.items.some((item) => item.id === 'deno' && !item.required && item.state === 'missing')) {
      list.push(notice('deno', 'info'));
    }
    return list;
  }

  /** One notice for every reason for which jobs wait, unless a paused site or a hold has its own. */
  waitingNotices(notice) {
    const own = ['bot_check', 'rate_limited', 'archive_keys', 'cookies_file', 'disk_full'];
    const waiting = this.ownJobs().filter(
      (job) => job.state === 'queued' && job.next_run_at && job.problem && !own.includes(job.problem.key)
    );
    return [...new Set(waiting.map((job) => job.problem.key))].map((key) => {
      const jobs = waiting.filter((job) => job.problem.key === key);
      const time = jobs.map((job) => job.next_run_at).sort()[0];
      return notice('waiting', 'info', { reasons: [key], time }, jobs.length);
    });
  }

  setupView() {
    const items = this.items.map((item) => {
      const rejected = item.id === 'archive_keys' && this.hold === 'archive_keys';
      return rejected ? { ...item, state: 'rejected' } : item;
    });
    return { ready: this.complete(), checked_at: iso(this.now()), items };
  }

  /** A part of the setup appears, as if somebody had run the command. */
  install(id) {
    const ready = exampleBody('setup.check.json').items.find((item) => item.id === id);
    const required = this.items.find((item) => item.id === id)?.required ?? true;
    this.items = this.items.map((item) => (item.id === id ? { ...ready, required } : item));
    this.serverChanged();
  }

  setKeys(body) {
    if (this.keys.source === 'environment') return fail(409, 'keys_environment');
    const { access_key: access, secret_key: secret } = body ?? {};
    if (!access || !secret) return fail(422, 'keys_required', access ? 'secret_key' : 'access_key');
    if (!keyForm.test(access)) return fail(422, 'keys_format', 'access_key');
    if (!keyForm.test(secret)) return fail(422, 'keys_format', 'secret_key');
    if (access.startsWith('REJECTED')) return fail(422, 'keys_rejected');
    if (this.keysNotSaved) return this.keysNotSaved;
    const known = access.startsWith('EXAMPLE') ? 'accepted' : 'unknown';
    this.keys = { ...exampleBody('keys.put.json'), state: known };
    if (this.hold === 'archive_keys') this.release();
    this.install('archive_keys');
    this.onKeys?.();
    return ok(this.keys);
  }

  resumeSite(host) {
    if (!/^[\w.-]+$/.test(host ?? '')) return fail(400, 'bad_request', 'site');
    const site = host.split('.').slice(-2).join('.');
    this.sites = this.sites.filter((pause) => pause.site !== site);
    const waiting = this.jobs.filter(
      (job) => job.state === 'queued' && job.problem?.key === 'bot_check' && job.site.endsWith(site)
    );
    for (const job of waiting) {
      job.next_run_at = null;
      this.changed(job);
    }
    this.emit('refresh', { topics: ['overview'] });
    return ok({ jobs: waiting.length });
  }

  changeRoute(name, action) {
    const route = this.siteRoutes.find((one) => one.name === name);
    if (!route) return fail(404, 'not_found');
    const failed = route.problem !== null && route.problem !== 'off';
    if (action === 'test') return ok(exampleBody(failed ? 'routes.test-failed.json' : 'routes.test.json'));
    const changed = action === 'on' ? { state: 'up', problem: null } : { state: 'off', problem: 'off' };
    this.siteRoutes = this.siteRoutes.map((one) => (one === route ? { ...one, ...changed } : one));
    return ok({ routes: this.siteRoutes });
  }

  release() {
    this.hold = null;
    for (const job of this.jobs.filter((other) => other.problem?.on_hold)) {
      job.problem = null;
      this.changed(job);
    }
  }

  // Jobs

  ownJobs() {
    return this.role === 'admin' ? this.jobs : this.jobs.filter((job) => job.owner.id === 123456789);
  }

  ownChannels() {
    return this.role === 'admin'
      ? this.channels
      : this.channels.filter((channel) => channel.owner.id === 123456789);
  }

  /** A job as in lists: without the part that only its own address has, and without what users may not see. */
  jobView(job) {
    const { live: _live, extras: _extras, ...view } = job;
    return this.forRole(view);
  }

  forRole(job) {
    if (this.role === 'admin' || !job.problem) return { ...job };
    return { ...job, problem: { ...job.problem, command: null, detail: null } };
  }

  listJobs(query) {
    const view = query.get('view') ?? 'queue';
    const states = views[view];
    if (!states) return fail(400, 'bad_request', 'view');
    const limit = Number(query.get('limit') ?? 50);
    if (!(limit >= 1 && limit <= 100)) return fail(400, 'bad_request', 'limit');
    const offset = Number(query.get('offset') ?? 0);
    const state = query.get('state');
    const q = (query.get('q') ?? '').toLowerCase();
    const found = this.ownJobs().filter(
      (job) =>
        states.includes(job.state) &&
        (!state || job.state === state) &&
        (!q || job.url.toLowerCase().includes(q) || job.id.includes(q))
    );
    const jobs = view === 'history' ? lastEnded(found) : view === 'queue' ? nextFirst(found) : found;
    return ok({
      jobs: jobs.slice(offset, offset + limit).map((job) => this.jobView(job)),
      has_more: jobs.length > offset + limit
    });
  }

  withJob(id, use) {
    const job = this.ownJobs().find((other) => other.id === id);
    return job ? use(job) : fail(404, 'not_found');
  }

  detail(job) {
    return ok({
      ...this.forRole(job),
      live: job.live ?? null,
      extras: job.extras ?? exampleBody('jobs.get-downloading.json').extras
    });
  }

  getJob(id) {
    return this.withJob(id, (job) => this.detail(job));
  }

  retry(job) {
    if (!job.can_retry) return fail(409, 'job_not_retryable');
    if (this.jobs.some((other) => other !== job && other.url === job.url && other.can_cancel)) {
      return fail(409, 'job_replaced');
    }
    Object.assign(job, { state: 'queued', attempts: 0, problem: null, finished_at: null });
    this.changed(job);
    return this.detail(job);
  }

  cancel(job) {
    if (!job.can_cancel) return fail(409, 'job_not_cancellable');
    Object.assign(job, {
      state: 'cancelled',
      problem: null,
      next_run_at: null,
      finished_at: iso(this.now())
    });
    this.changed(job);
    return this.detail(job);
  }

  withChannel(id, use) {
    const channel = this.ownChannels().find((other) => other.id === id);
    return channel ? use(channel) : fail(404, 'not_found');
  }

  getChannel(id, action) {
    return this.withChannel(id, (channel) =>
      action === 'videos' ? channelVideos(this, channel) : ok(channel)
    );
  }
}
