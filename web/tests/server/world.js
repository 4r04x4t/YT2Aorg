// A computer for one test: a home folder of its own, the real program, and tools that only look real.
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync
} from 'node:fs';
import net from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout } from 'node:timers/promises';
import { fileURLToPath } from 'node:url';
import { goodKeys, Outside } from './outside.js';

const ytdlp = fileURLToPath(new URL('ytdlp.js', import.meta.url));

/** How long the program may take for a command, also on a busy machine. */
const patience = 60_000;

/**
 * @typedef {object} Video
 * @property {string} title
 * @property {number} [duration] seconds
 * @property {number} [bytes]
 * @property {string} [fail] what yt-dlp says instead of finding the video
 * @property {string} [channel]
 */

export class World {
  /** @param {{program: string, tls: {cert: string, key: string, file: string, keyFile: string}}} given */
  constructor(given) {
    this.given = given;
    this.dir = mkdtempSync(join(tmpdir(), 'yt2aorg-web-'));
    this.home = join(this.dir, 'home');
    this.data = join(this.home, 'yt2aorg');
    this.tools = join(this.dir, 'tools');
    this.outside = new Outside();
    /** Other servers of a test that the browser may ask. */
    this.addresses = [];
    this.site = { videos: {}, channels: {} };
    /** Everything that the server printed, over all its starts. */
    this.output = '';
    for (const folder of [this.data, this.tools]) mkdirSync(folder, { recursive: true });
    symlinkSync(given.program, join(this.tools, 'yt2aorg'));
    symlinkSync('/usr/bin/env', join(this.tools, 'env'));
    this.saveSite();
  }

  async open() {
    await this.outside.open(this.given.tls);
    this.port = await freePort();
    this.address = `http://127.0.0.1:${this.port}`;
    this.configure();
  }

  async close() {
    await this.stop();
    await this.outside.close();
    rmSync(this.dir, { recursive: true, force: true });
  }

  /** @param {string} [web] further lines for the section web: */
  configure(web = '') {
    const lines = [
      'ramdisk: "off"',
      'reserve: 10MB',
      'server:',
      '  poll: 200ms',
      'web:',
      `  listen: 127.0.0.1:${this.port}`,
      web
    ];
    writeFileSync(join(this.data, 'config.yaml'), lines.join('\n'), { mode: 0o600 });
  }

  /** Puts tools into the PATH of the server. @param {...('yt-dlp' | 'deno' | 'ffmpeg')} names */
  install(...names) {
    const lines = {
      'yt-dlp': `exec '${process.execPath}' '${ytdlp}' '${this.dir}' "$@"`,
      deno: 'echo "deno 2.9.8 (stable, release, x86_64-unknown-linux-gnu)"',
      ffmpeg: 'echo "ffmpeg version n9.1 Copyright (c) 2000-2026 the FFmpeg developers"'
    };
    for (const name of names) {
      writeFileSync(join(this.tools, name), `#!/bin/sh\n${lines[name]}\n`);
      chmodSync(join(this.tools, name), 0o755);
    }
  }

  /** @param {string} id @param {Video} video */
  publish(id, video) {
    this.site.videos[id] = { duration: 95, bytes: 300_000, ...video };
    this.saveSite();
  }

  /** @param {string} id @param {string} handle @param {string[]} videos */
  openChannel(id, handle, videos) {
    this.site.channels[id] = { handle, videos };
    this.outside.feeds.set(id, []);
    this.saveSite();
  }

  saveSite() {
    writeFileSync(join(this.dir, 'site.json'), JSON.stringify(this.site));
  }

  /** Lets the download of a video stop at 40 % until the returned function is called. @param {string} id */
  holdDownload(id) {
    const file = join(this.dir, `hold-${id}`);
    writeFileSync(file, '');
    return () => rmSync(file, { force: true });
  }

  /** Stores working keys as `yt2aorg setup` does. */
  saveKeys() {
    mkdirSync(join(this.keysFile, '..'), { recursive: true });
    writeFileSync(this.keysFile, `[s3]\naccess = ${goodKeys.access}\nsecret = ${goodKeys.secret}\n`, {
      mode: 0o600
    });
  }

  get keysFile() {
    return join(this.home, 'ia.ini');
  }

  /** @returns {Record<string, string>} what a terminal on this computer knows */
  get environment() {
    return {
      HOME: this.home,
      YT2AORG_HOME: this.data,
      IA_CONFIG_FILE: this.keysFile,
      // Only env besides the tools: what is installed on the real computer must not matter.
      PATH: this.tools,
      TMPDIR: this.dir,
      USER: 'someone',
      LANG: 'en_US.UTF-8',
      HTTPS_PROXY: this.outside.address,
      HTTP_PROXY: this.outside.address,
      SSL_CERT_FILE: this.given.tls.file
    };
  }

  /** @param {string} program @param {string[]} args */
  run(program, args) {
    const child = spawn(program, args, {
      cwd: this.home,
      stdio: ['ignore', 'pipe', 'pipe'],
      env: this.environment
    });
    const printed = { text: '' };
    for (const stream of [child.stdout, child.stderr]) {
      stream.setEncoding('utf8').on('data', (text) => {
        printed.text += text;
      });
    }
    return { child, printed, ended: once(child, 'close') };
  }

  /** Runs yt2aorg to its end. @param {...string} args */
  command(...args) {
    return this.finish(this.run(join(this.tools, 'yt2aorg'), args));
  }

  /** Runs a line as if somebody typed it into a terminal of this computer. @param {string} line */
  type(line) {
    return this.finish(this.run('/bin/sh', ['-c', line]));
  }

  async finish({ child, printed, ended }) {
    const timer = globalThis.setTimeout(() => child.kill('SIGKILL'), patience);
    const [code] = await ended;
    clearTimeout(timer);
    return { code, text: printed.text };
  }

  /**
   * Starts `yt2aorg serve` and waits until it says that the web interface is there. Nobody connects to the
   * port to find out: when it is taken, that would reach a stranger, such as an SSH tunnel to a real server.
   */
  async start() {
    this.server = this.run(join(this.tools, 'yt2aorg'), ['serve']);
    const { child, printed } = this.server;
    const end = Date.now() + patience;
    while (!printed.text.includes('web interface ready')) {
      const off = printed.text.includes('Web interface: off');
      if (off || child.exitCode !== null || Date.now() > end) {
        throw new Error(`the web interface did not start:\n${printed.text}`);
      }
      await setTimeout(50);
    }
  }

  /** Stops the server as a service manager does. */
  async stop() {
    if (!this.server) return;
    const { child, printed, ended } = this.server;
    this.server = undefined;
    child.kill('SIGTERM');
    const timer = globalThis.setTimeout(() => child.kill('SIGKILL'), 20_000);
    await ended;
    clearTimeout(timer);
    this.output += printed.text;
    if (child.exitCode !== 0) {
      throw new Error(`the server ended with ${child.exitCode ?? child.signalCode}:\n${printed.text}`);
    }
  }

  /** Ends the server without a warning, as a power failure does. */
  async kill() {
    const { child, printed, ended } = this.server;
    this.server = undefined;
    child.kill('SIGKILL');
    await ended;
    this.output += printed.text;
  }

  /** What the running server printed so far. */
  get printed() {
    return this.output + (this.server?.printed.text ?? '');
  }

  /** The link that `yt2aorg web login` prints. */
  async loginLink() {
    const { code, text } = await this.command('web', 'login');
    const link = /https?:\S+#t=\S+/.exec(text)?.[0];
    if (code !== 0 || !link) throw new Error(`web login ended with ${code}:\n${text}`);
    return link;
  }

  /** Changes the stored logins while the server does not run. @param {(session: any) => void} change */
  changeSessions(change) {
    const file = join(this.data, 'web', 'sessions.json');
    const stored = JSON.parse(readFileSync(file, 'utf8'));
    for (const session of Object.values(stored.sessions)) change(session);
    writeFileSync(file, JSON.stringify(stored), { mode: 0o600 });
  }

  exists(...path) {
    return existsSync(join(this.data, ...path));
  }

  /** The links that the site was asked about, in this order. */
  runs() {
    const file = join(this.dir, 'runs');
    return existsSync(file) ? readFileSync(file, 'utf8').trim().split('\n') : [];
  }
}

async function freePort() {
  const server = net.createServer().listen(0, '127.0.0.1');
  await once(server, 'listening');
  const { port } = server.address();
  server.close();
  await once(server, 'close');
  return port;
}
