// HTTP around the fake API. Only for development and tests: it listens on 127.0.0.1 and knows no secrets.
import { readFileSync, statSync } from 'node:fs';
import http from 'node:http';
import { setTimeout } from 'node:timers/promises';
import { extname, join, normalize } from 'node:path';
import { fileURLToPath } from 'node:url';
import { readHeaders } from './fixtures.js';
import { createScenario } from './scenarios.js';
import { tick } from './simulate.js';

const dist = fileURLToPath(new URL('../../internal/adapters/web/dist/', import.meta.url));
const types = {
  '.css': 'text/css; charset=utf-8',
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.png': 'image/png',
  '.svg': 'image/svg+xml',
  '.txt': 'text/plain; charset=utf-8',
  '.webmanifest': 'application/manifest+json'
};

export class FakeServer {
  /** @param {{scenario?: string, speed?: number}} [options] speed: how often time moves on per second */
  constructor({ scenario = 'busy', speed = 1 } = {}) {
    this.headers = readHeaders();
    this.streams = new Set();
    /** Every request, for tests that ask what the page did. */
    this.log = [];
    this.down = false;
    this.speed = speed;
    this.start(scenario);
  }

  /** @param {string} scenario */
  start(scenario) {
    clearInterval(this.timer);
    this.closeStreams();
    const sessions = this.api?.sessions;
    this.api = createScenario(scenario);
    if (sessions) this.api.sessions = sessions;
    this.age = 0;
    this.timer = setInterval(() => this.tick(), 1000 / this.speed);
    this.timer.unref();
  }

  stop() {
    clearInterval(this.timer);
    this.closeStreams();
  }

  tick() {
    this.age += 1 / this.speed;
    const { outage } = this.api;
    if (outage) this.setDown(this.age >= outage.from && this.age < outage.until);
    tick(this.api);
  }

  /** @param {boolean} down a server that is down closes every connection */
  setDown(down) {
    this.down = down;
    if (down) this.closeStreams();
  }

  closeStreams() {
    for (const response of this.streams) response.destroy();
    this.streams.clear();
  }

  /** @returns {Promise<boolean>} whether the request was for the API */
  async handleApi(request, response) {
    const { pathname } = new URL(request.url, 'http://127.0.0.1');
    if (!pathname.startsWith('/api/') && !pathname.startsWith('/__fake/')) return false;
    if (this.down) {
      request.socket.destroy();
      return true;
    }
    const body = await readJson(request);
    this.log.push({ method: request.method, url: request.url, headers: request.headers, body });
    if (pathname === '/__fake/scenario') {
      this.start(body.name);
      this.send(response, { status: 204, headers: {}, body: null });
    } else if (pathname === '/api/v1/events') {
      this.stream(request, response);
    } else {
      await this.answer(request, response, body);
    }
    return true;
  }

  async answer(request, response, body) {
    const answer = this.api.request({
      method: request.method,
      url: request.url,
      headers: request.headers,
      body
    });
    if (this.api.delay) await setTimeout(this.api.delay);
    if (this.loses(request, answer)) cutOff(response);
    else this.send(response, answer);
  }

  /** The write was carried out, but its first answer never arrives. */
  loses({ method, url }, answer) {
    const lost = this.api.loseFirst;
    const kind = `${method} ${url.replace(/[0-9a-f]{32}/, 'id')}`;
    if (!lost || method === 'GET' || answer.status >= 400 || url.endsWith('/login') || lost.has(kind)) {
      return false;
    }
    lost.add(kind);
    return true;
  }

  send(response, { status, headers, body }) {
    const all = { ...this.headers.all, 'Cache-Control': this.headers.api_cache_control, ...headers };
    if (body !== null) all['Content-Type'] = 'application/json; charset=utf-8';
    response.writeHead(status, all);
    response.end(body === null ? undefined : JSON.stringify(body));
  }

  stream(request, response) {
    const known = this.api.request({ method: 'GET', url: '/api/v1/session', headers: request.headers });
    if (known.status !== 200) return this.send(response, known);
    if (!this.api.streamAllowed) {
      const body = { error: { code: 'rate_limited', field: null, params: { seconds: 60 } } };
      return this.send(response, { status: 429, headers: { 'Retry-After': '60' }, body });
    }
    response.writeHead(200, {
      ...this.headers.all,
      'Cache-Control': this.headers.api_cache_control,
      'Content-Type': 'text/event-stream'
    });
    response.write('retry: 3000\n\n');
    this.streams.add(response);
    const leave = this.api.subscribe((name, data) => {
      response.write(`event: ${name}\ndata: ${JSON.stringify(data)}\n\n`);
      if (name === 'bye') response.end();
    });
    response.on('close', () => {
      leave();
      this.streams.delete(response);
    });
    return undefined;
  }

  /** The built page, with the headers of the real server. */
  serveFile(request, response) {
    if (this.down) return request.socket.destroy();
    const { pathname } = new URL(request.url, 'http://127.0.0.1');
    const file = this.fileOf(pathname);
    const asset = pathname.startsWith('/assets/');
    const cache = asset ? this.headers.asset_cache_control : this.headers.page_cache_control;
    const type = types[extname(file)] ?? 'application/octet-stream';
    response.writeHead(200, { ...this.headers.all, 'Cache-Control': cache, 'Content-Type': type });
    return response.end(readFileSync(file));
  }

  fileOf(pathname) {
    const file = join(dist, normalize(pathname));
    const isFile = file.startsWith(dist) && statSync(file, { throwIfNoEntry: false })?.isFile();
    return isFile ? file : join(dist, 'index.html');
  }

  /**
   * @param {number} [port] 0 for any free one
   * @returns {Promise<string>} the address
   */
  async listen(port = 0) {
    this.server = http.createServer(async (request, response) => {
      if (!(await this.handleApi(request, response))) this.serveFile(request, response);
    });
    await new Promise((resolve, reject) => {
      this.server.once('error', reject);
      this.server.listen(port, '127.0.0.1', () => resolve(undefined));
    });
    return `http://127.0.0.1:${this.server.address().port}`;
  }

  async close() {
    this.stop();
    this.server?.closeAllConnections();
    await new Promise((resolve) => {
      if (this.server) this.server.close(resolve);
      else resolve(undefined);
    });
  }
}

/** A browser repeats a request by itself when nothing at all came back, so the answer begins and then ends. */
function cutOff(response) {
  response.writeHead(200, { 'Content-Length': 1000 });
  response.write('{', () => response.destroy());
}

async function readJson(request) {
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  if (chunks.length === 0) return null;
  try {
    return JSON.parse(Buffer.concat(chunks).toString('utf8'));
  } catch {
    return null;
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const server = new FakeServer({ scenario: process.env.FAKE });
  const address = await server.listen(Number(process.env.PORT ?? 4173));
  process.stdout.write(`${address}/login#t=good\n`);
}
