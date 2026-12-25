/**
 * Keeps the page up to date: an event stream while it works, polling when it does not get through,
 * and an honest "the server does not answer" when nothing does.
 *
 * live ──► connecting (lost, tried again) ──► polling (refused, or lost three times in a minute)
 *   any ──► offline (no answer to a question) ──► connecting        any ──► asleep (page hidden)
 */

/** @typedef {'connecting' | 'live' | 'polling' | 'offline' | 'asleep'} Mode */
/** @typedef {'ok' | 'logged_out' | 'no_answer'} Pong */

/** @type {readonly string[]} */
export const eventNames = [
  'hello',
  'job',
  'job_gone',
  'progress',
  'preview',
  'channel_request',
  'server',
  'refresh',
  'bye'
];

const second = 1000;
const hiddenLimit = 30 * second;
const retryAfter = 3 * second;
const streamAgain = 60 * second;
/** A proxy that collects the answer before it passes it on never delivers a stream. */
const helloLimit = 10 * second;
const failureWindow = 60 * second;
const failuresAllowed = 3;
const offlineSteps = [2, 4, 8, 15, 30].map((seconds) => seconds * second);
/** readyState of an EventSource that the server refused; the browser does not try again. */
const closed = 2;

/**
 * @typedef {object} Source the part of EventSource that is used here
 * @property {number} readyState
 * @property {(name: string, listener: (event: any) => void) => void} addEventListener
 * @property {() => void} close
 */

/**
 * @typedef {object} ConnectionOptions
 * @property {() => Source} open
 * @property {() => Promise<Pong>} ping asks the server for the session
 * @property {{hidden: () => boolean, listen: (changed: () => void) => () => void}} page
 * @property {(mode: Mode) => void} onMode
 * @property {(name: string, data: any) => void} onEvent
 * @property {() => void} onReload the page has to load its data again
 * @property {() => void} onBack the server answers again
 * @property {() => void} onLoggedOut
 */

/** @param {ConnectionOptions} options */
export function createConnection(options) {
  return new Connection(options);
}

class Connection {
  /** @param {ConnectionOptions} options */
  constructor(options) {
    this.options = options;
    /** @type {Mode} */
    this.mode = 'asleep';
    /** @type {Source | null} */
    this.source = null;
    /** @type {number[]} */
    this.failures = [];
    this.attempt = 0;
    /** Answers that belong to an earlier state are ignored. */
    this.generation = 0;
    /** The generation whose question to the server is still open. */
    this.asking = -1;
    /** @type {ReturnType<typeof setTimeout> | undefined} */
    this.timer = undefined;
    /** @type {ReturnType<typeof setTimeout> | undefined} */
    this.sleepTimer = undefined;
    /** @type {(() => void) | null} */
    this.unlisten = null;
  }

  start() {
    if (this.unlisten) return;
    this.unlisten = this.options.page.listen(() => this.visibilityChanged());
    this.connect('connecting');
  }

  stop() {
    this.unlisten?.();
    this.unlisten = null;
    clearTimeout(this.sleepTimer);
    this.rest();
    this.failures = [];
    this.setMode('asleep');
  }

  /** A request of the page got no answer. Ask once before saying so. */
  suspect() {
    if (this.mode === 'offline' || this.mode === 'asleep') return;
    this.verify(false, false);
  }

  /** A request of the page got an answer although we thought that nobody is there. */
  answered() {
    if (this.mode === 'offline' && this.asking !== this.generation) this.back();
  }

  /** Something hints that the network is back. */
  retryNow() {
    if (this.mode === 'offline') this.verify(false, false);
  }

  visibilityChanged() {
    clearTimeout(this.sleepTimer);
    if (this.options.page.hidden()) {
      this.sleepTimer = setTimeout(() => this.sleep(), hiddenLimit);
    } else if (this.mode === 'asleep') {
      this.connect('connecting');
    } else if (this.mode === 'offline') {
      this.attempt = 0;
      this.verify(false, false);
    }
  }

  sleep() {
    if (this.mode === 'offline') return this.rest();
    this.rest();
    return this.setMode('asleep');
  }

  /** Ends everything that is under way, without changing what the user sees. */
  rest() {
    this.generation += 1;
    clearTimeout(this.timer);
    this.source?.close();
    this.source = null;
  }

  /** @param {Mode} mode */
  setMode(mode) {
    if (this.mode === mode) return;
    this.mode = mode;
    this.options.onMode(mode);
  }

  /** @param {Mode} mode what is shown until the stream is open */
  connect(mode) {
    this.rest();
    this.setMode(mode);
    const source = this.options.open();
    this.source = source;
    for (const name of eventNames) {
      source.addEventListener(name, (event) => {
        if (this.source === source) this.receive(name, event.data);
      });
    }
    source.addEventListener('error', () => {
      if (this.source === source) this.verify(source.readyState === closed, true);
    });
    this.later(helloLimit, () => this.verify(true, true));
  }

  /**
   * @param {string} name
   * @param {string} text
   */
  receive(name, text) {
    const data = parse(text);
    if (data === undefined) return;
    if (name === 'bye') return this.ended(data.reason);
    if (name === 'hello') {
      clearTimeout(this.timer);
      this.setMode('live');
      this.options.onEvent(name, data);
      return this.options.onReload();
    }
    return this.options.onEvent(name, data);
  }

  /** @param {string} reason */
  ended(reason) {
    if (reason === 'logged_out') return this.loggedOut();
    this.rest();
    return this.later(retryAfter, () => this.verify(false, true));
  }

  loggedOut() {
    this.stop();
    this.options.onLoggedOut();
  }

  /**
   * EventSource does not say why it failed, so the session is asked.
   * @param {boolean} refused the stream got an answer other than 200
   * @param {boolean} streamLost
   */
  async verify(refused, streamLost) {
    if (streamLost) this.rest();
    const generation = this.generation;
    if (this.asking === generation) return;
    this.asking = generation;
    const pong = await this.options.ping();
    if (generation !== this.generation) return;
    this.asking = -1;
    if (pong === 'logged_out') this.loggedOut();
    else if (pong === 'no_answer') this.offline();
    else if (this.mode === 'offline') this.back();
    else if (streamLost) this.streamFailed(refused);
  }

  /** @param {boolean} refused */
  streamFailed(refused) {
    const now = Date.now();
    this.failures = [...this.failures.filter((at) => now - at < failureWindow), now];
    if (refused || this.failures.length >= failuresAllowed) return this.poll();
    this.setMode('connecting');
    return this.later(retryAfter, () => this.connect('connecting'));
  }

  poll() {
    const already = this.mode === 'polling';
    this.setMode('polling');
    if (!already) this.options.onReload();
    this.later(streamAgain, () => this.connect('polling'));
  }

  offline() {
    this.rest();
    if (this.mode !== 'offline') this.attempt = 0;
    this.setMode('offline');
    const delay = offlineSteps[Math.min(this.attempt, offlineSteps.length - 1)] ?? 30 * second;
    this.attempt += 1;
    this.later(delay, () => this.verify(false, false));
  }

  back() {
    this.failures = [];
    this.options.onBack();
    this.connect('connecting');
  }

  /**
   * @param {number} delay
   * @param {() => void} next
   */
  later(delay, next) {
    clearTimeout(this.timer);
    this.timer = setTimeout(next, delay);
  }
}

/** @param {string} text */
function parse(text) {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}
