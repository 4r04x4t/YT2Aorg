// The internet of the test: archive.org and the channel feed of YouTube on 127.0.0.1, behind a proxy. The real
// program finds them through HTTPS_PROXY and SSL_CERT_FILE, so it needs no hook. Every other address is
// refused and written down.
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import http from 'node:http';
import https from 'node:https';
import net from 'node:net';

/** The keys that this archive.org accepts at first. */
export const goodKeys = { access: 'EXAMPLEaccess001', secret: 'EXAMPLEsecret001' };

const hosts = ['archive.org', 's3.us.archive.org', 'www.youtube.com'];

/**
 * @typedef {{name: string, size: number, md5: string}} StoredFile
 * @typedef {{metadata: Record<string, string>, files: StoredFile[]}} Item
 */

export class Outside {
  constructor() {
    /** @type {Map<string, Item>} */
    this.items = new Map();
    /** @type {Map<string, {id: string, title: string, published: string}[]>} videos in the feed of a channel */
    this.feeds = new Map();
    /** What the feed calls every channel. */
    this.channelName = 'Example channel';
    /** Addresses that the program wanted to reach although nothing here offers them. */
    this.refused = [];
    /** Requests to archive.org, without the keys. */
    this.log = [];
    this.down = false;
    this.sockets = new Set();
    /** The keys that are accepted now. */
    this.keys = goodKeys;
    /** @type {{promise: Promise<void>, release: () => void} | null} */
    this.held = null;
  }

  /** @param {{cert: string, key: string}} tls */
  async open(tls) {
    this.archive = https.createServer(tls, (request, response) => {
      this.answer(request, response).catch(() => response.destroy());
    });
    this.proxy = http.createServer((request, response) => {
      this.refused.push(request.url);
      response.writeHead(403).end();
    });
    this.proxy.on('connect', (request, socket, head) => this.connect(request, socket, head));
    for (const server of [this.archive, this.proxy]) {
      server.on('connection', (socket) => this.keep(socket));
      server.listen(0, '127.0.0.1');
      await once(server, 'listening');
    }
    this.address = `http://127.0.0.1:${this.proxy.address().port}`;
  }

  async close() {
    this.release();
    for (const socket of this.sockets) socket.destroy();
    for (const server of [this.archive, this.proxy]) {
      server.close();
      await once(server, 'close');
    }
  }

  keep(socket) {
    this.sockets.add(socket);
    socket.on('error', () => {});
    socket.on('close', () => this.sockets.delete(socket));
  }

  connect(request, socket, head) {
    const [host, port] = request.url.split(':');
    if (!hosts.includes(host) || port !== '443') {
      this.refused.push(request.url);
      socket.end('HTTP/1.1 403 Forbidden\r\n\r\n');
      return;
    }
    if (this.down) {
      socket.destroy();
      return;
    }
    const inside = net.connect(this.archive.address().port, '127.0.0.1', () => {
      socket.write('HTTP/1.1 200 Connection established\r\n\r\n');
      inside.write(head);
      inside.pipe(socket).pipe(inside);
    });
    this.keep(inside);
  }

  async answer(request, response) {
    const url = new URL(request.url, `https://${request.headers.host}`);
    if (url.hostname === 's3.us.archive.org') {
      await this.s3(request, response, url);
    } else if (url.pathname.startsWith('/metadata/')) {
      json(response, this.document(decodeURIComponent(url.pathname.slice('/metadata/'.length))));
    } else if (url.pathname === '/advancedsearch.php') {
      json(response, { response: { numFound: 0, start: 0, docs: [] } });
    } else if (url.pathname === '/feeds/videos.xml' && this.feeds.has(url.searchParams.get('channel_id'))) {
      response.writeHead(200, { 'Content-Type': 'application/atom+xml' });
      response.end(feed(this.feeds.get(url.searchParams.get('channel_id')), this.channelName));
    } else {
      this.refused.push(url.href);
      response.writeHead(404).end();
    }
  }

  async s3(request, response, url) {
    const problem = keyProblem(this.keys, request.headers.authorization);
    this.log.push(`${request.method} ${url.pathname}${url.search}${problem ? ` ${problem}` : ''}`);
    if (request.method === 'GET' && url.searchParams.has('check_auth')) {
      json(
        response,
        problem ? { error: 'The AWS Access Key Id is not known.' } : { authorized: true, username: 'someone' }
      );
      return;
    }
    const [, item, name] = /^\/([^/]+)\/(.+)$/.exec(decodeURIComponent(url.pathname)) ?? [];
    if (request.method !== 'PUT' || !name) return refuse(response, 405, 'MethodNotAllowed');
    if (problem) return refuse(response, 403, problem);
    await this.store(request, response, item, name);
  }

  /** Like archive.org, it creates the item before the file has arrived. */
  async store(request, response, item, name) {
    if (!this.items.has(item)) this.items.set(item, { metadata: metadata(request.headers), files: [] });
    const total = Number(request.headers['content-length']);
    const digest = createHash('md5');
    let size = 0;
    for await (const chunk of request) {
      digest.update(chunk);
      size += chunk.length;
      if (size >= total / 2 && name.endsWith('.mp4')) await this.held?.promise;
    }
    const files = this.items.get(item).files.filter((file) => file.name !== name);
    this.items.get(item).files = [...files, { name, size, md5: digest.digest('hex') }];
    response.writeHead(200).end();
  }

  /** An item of an upload that broke off: it holds no video. @param {string} id @param {string} source */
  addEmptyItem(id, source) {
    const files = [{ name: `${id}.description`, size: 20, md5: 'c'.repeat(32) }];
    this.items.set(id, { metadata: { collection: 'test_collection', originalurl: source }, files });
  }

  /** Stops the next videos half way until release() is called. */
  hold() {
    let release = () => {};
    const promise = new Promise((resolve) => {
      release = () => resolve(undefined);
    });
    this.held = { promise, release };
  }

  release() {
    this.held?.release();
    this.held = null;
  }

  /** The answer of the Metadata API; {} for an item that does not exist. */
  document(id) {
    const item = this.items.get(id);
    if (!item) return {};
    const own = {
      name: `${id}_meta.xml`,
      source: 'original',
      format: 'Metadata',
      size: '1210',
      md5: 'b'.repeat(32)
    };
    const files = item.files.map((file) => ({
      name: file.name,
      source: 'original',
      format: file.name.endsWith('.mp4') ? 'h.264' : 'Unknown',
      size: String(file.size),
      md5: file.md5
    }));
    return {
      created: 1,
      files_count: files.length + 1,
      files: [own, ...files],
      metadata: { identifier: id, ...item.metadata }
    };
  }
}

function keyProblem(keys, authorization = '') {
  const [access, secret] = authorization.replace(/^LOW /, '').split(':');
  if (access !== keys.access) return 'InvalidAccessKeyId';
  return secret === keys.secret ? '' : 'SignatureDoesNotMatch';
}

/** The fields of an item: x-archive-meta01-subject: uri(...) and the like. */
function metadata(headers) {
  const fields = {};
  for (const [name, value] of Object.entries(headers)) {
    const field = /^x-archive-meta\d*-(.+)$/.exec(name)?.[1];
    if (field) {
      fields[field.replaceAll('--', '_')] = decodeURIComponent(String(value).replace(/^uri\((.*)\)$/, '$1'));
    }
  }
  return fields;
}

function feed(videos, name) {
  const entries = videos.map(
    ({ id, title, published }) =>
      `<entry><yt:videoId>${id}</yt:videoId><title>${title}</title>` +
      `<link rel="alternate" href="https://www.youtube.com/watch?v=${id}"/>` +
      `<published>${published}</published><updated>${published}</updated></entry>`
  );
  return (
    '<?xml version="1.0" encoding="UTF-8"?><feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" ' +
    `xmlns="http://www.w3.org/2005/Atom"><title>${name}</title>${entries.join('')}</feed>`
  );
}

function json(response, body) {
  response.writeHead(200, { 'Content-Type': 'application/json' });
  response.end(JSON.stringify(body));
}

function refuse(response, status, code) {
  response.writeHead(status, { 'Content-Type': 'application/xml', Connection: 'close' });
  response.end(
    `<?xml version='1.0' encoding='UTF-8'?><Error><Code>${code}</Code><Message>${code}</Message></Error>`
  );
}
