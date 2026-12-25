import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createConnection } from '../../src/lib/api/events.js';

/** An event stream that the test controls. */
class FakeSource {
  constructor() {
    this.readyState = 0;
    this.listeners = new Map();
    this.closed = false;
  }
  addEventListener(name, listener) {
    this.listeners.set(name, listener);
  }
  close() {
    this.closed = true;
    this.readyState = 2;
  }
  emit(name, data) {
    this.listeners.get(name)?.({ data: JSON.stringify(data) });
  }
  emitText(name, data) {
    this.listeners.get(name)?.({ data });
  }
  lose() {
    this.readyState = 0;
    this.listeners.get('error')?.({});
  }
  refuse() {
    this.readyState = 2;
    this.listeners.get('error')?.({});
  }
}

function setup() {
  const sources = [];
  const page = { isHidden: false, changed: () => {} };
  const calls = { modes: [], events: [], reloads: 0, back: 0, loggedOut: 0, pings: 0 };
  const server = { answer: 'ok' };
  const connection = createConnection({
    open() {
      const source = new FakeSource();
      sources.push(source);
      return source;
    },
    async ping() {
      calls.pings += 1;
      return server.answer;
    },
    page: {
      hidden: () => page.isHidden,
      listen(changed) {
        page.changed = changed;
        return () => {
          page.changed = () => {};
        };
      }
    },
    onMode: (mode) => calls.modes.push(mode),
    onEvent: (name, data) => calls.events.push([name, data]),
    onReload: () => (calls.reloads += 1),
    onBack: () => (calls.back += 1),
    onLoggedOut: () => (calls.loggedOut += 1)
  });
  return {
    connection,
    calls,
    server,
    sources,
    latest: () => sources.at(-1),
    hide() {
      page.isHidden = true;
      page.changed();
    },
    show() {
      page.isHidden = false;
      page.changed();
    }
  };
}

const settle = () => vi.advanceTimersByTimeAsync(0);
const wait = (seconds) => vi.advanceTimersByTimeAsync(seconds * 1000);

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe('a working stream', () => {
  it('loads the data again after every hello and passes events on', async () => {
    const t = setup();
    t.connection.start();
    expect(t.connection.mode).toBe('connecting');
    t.latest().emit('hello', { build: 'a' });
    expect(t.connection.mode).toBe('live');
    expect(t.calls.reloads).toBe(1);
    t.latest().emit('progress', { job_id: 'x' });
    expect(t.calls.events).toEqual([
      ['hello', { build: 'a' }],
      ['progress', { job_id: 'x' }]
    ]);
    await wait(120);
    expect(t.sources).toHaveLength(1);
  });

  it('ignores an event that is not JSON', () => {
    const t = setup();
    t.connection.start();
    t.latest().emitText('job', '{"id":');
    expect(t.calls.events).toEqual([]);
  });

  it('connects again three seconds after a loss', async () => {
    const t = setup();
    t.connection.start();
    t.latest().emit('hello', {});
    t.latest().lose();
    await settle();
    expect(t.connection.mode).toBe('connecting');
    await wait(2.9);
    expect(t.sources).toHaveLength(1);
    await wait(0.2);
    expect(t.sources).toHaveLength(2);
    t.latest().emit('hello', {});
    expect(t.calls.reloads).toBe(2);
  });
});

describe('a stream that does not get through', () => {
  it('polls after three losses within a minute and tries the stream every minute', async () => {
    const t = setup();
    t.connection.start();
    for (let i = 0; i < 3; i++) {
      t.latest().lose();
      await wait(i < 2 ? 3 : 0);
    }
    expect(t.connection.mode).toBe('polling');
    expect(t.calls.reloads).toBe(1);
    expect(t.sources).toHaveLength(3);
    await wait(60);
    expect(t.sources).toHaveLength(4);
    expect(t.connection.mode).toBe('polling');
    t.latest().emit('hello', {});
    expect(t.connection.mode).toBe('live');
  });

  it('forgets losses that are older than a minute', async () => {
    const t = setup();
    t.connection.start();
    for (let i = 0; i < 4; i++) {
      t.latest().emit('hello', {});
      await wait(40);
      t.latest().lose();
      await wait(3);
    }
    expect(t.connection.mode).toBe('connecting');
  });

  it('polls at once when the server refuses the stream while logged in', async () => {
    const t = setup();
    t.connection.start();
    t.latest().refuse();
    await settle();
    expect(t.connection.mode).toBe('polling');
    expect(t.calls.loggedOut).toBe(0);
  });

  it('polls when a proxy holds the stream back', async () => {
    const t = setup();
    t.connection.start();
    await wait(10);
    expect(t.sources[0].closed).toBe(true);
    expect(t.connection.mode).toBe('polling');
  });

  it('goes to the login page when the stream is refused because the session ended', async () => {
    const t = setup();
    t.server.answer = 'logged_out';
    t.connection.start();
    t.latest().refuse();
    await settle();
    expect(t.calls.loggedOut).toBe(1);
    await wait(300);
    expect(t.sources).toHaveLength(1);
  });
});

describe('no answer at all', () => {
  it('asks again after 2, 4, 8, 15 and then every 30 seconds', async () => {
    const t = setup();
    t.connection.start();
    t.latest().emit('hello', {});
    t.server.answer = 'no_answer';
    t.latest().lose();
    await settle();
    expect(t.connection.mode).toBe('offline');
    const pings = [t.calls.pings];
    for (const seconds of [2, 4, 8, 15, 30, 30]) {
      await wait(seconds - 0.1);
      expect(t.calls.pings).toBe(pings.at(-1));
      await wait(0.1);
      pings.push(t.calls.pings);
    }
    expect(pings).toEqual([1, 2, 3, 4, 5, 6, 7]);
    t.server.answer = 'ok';
    await wait(30);
    expect(t.calls.back).toBe(1);
    expect(t.connection.mode).toBe('connecting');
    t.latest().emit('hello', {});
    expect(t.connection.mode).toBe('live');
  });

  it('asks the server once when a request of the page got no answer', async () => {
    const t = setup();
    t.connection.start();
    t.latest().emit('hello', {});
    t.connection.suspect();
    t.connection.suspect();
    await settle();
    expect(t.calls.pings).toBe(1);
    expect(t.connection.mode).toBe('live');
    t.server.answer = 'no_answer';
    t.connection.suspect();
    await settle();
    expect(t.connection.mode).toBe('offline');
    expect(t.latest().closed).toBe(true);
  });

  it('comes back at once when a request is answered or the network returns', async () => {
    const t = setup();
    t.connection.start();
    t.server.answer = 'no_answer';
    t.latest().lose();
    await settle();
    t.connection.answered();
    expect(t.calls.back).toBe(1);
    t.latest().lose();
    await settle();
    expect(t.connection.mode).toBe('offline');
    t.server.answer = 'ok';
    t.connection.retryNow();
    await settle();
    expect(t.calls.back).toBe(2);
  });
});

describe('a hidden page', () => {
  it('closes the stream after 30 seconds and opens it when the page returns', async () => {
    const t = setup();
    t.connection.start();
    t.latest().emit('hello', {});
    t.hide();
    await wait(29);
    expect(t.latest().closed).toBe(false);
    await wait(1);
    expect(t.latest().closed).toBe(true);
    expect(t.connection.mode).toBe('asleep');
    t.show();
    expect(t.sources).toHaveLength(2);
  });

  it('keeps the stream when the page returns in time', async () => {
    const t = setup();
    t.connection.start();
    t.latest().emit('hello', {});
    t.hide();
    await wait(20);
    t.show();
    await wait(60);
    expect(t.sources).toHaveLength(1);
    expect(t.connection.mode).toBe('live');
  });

  it('asks nothing while hidden and offline, and at once when it returns', async () => {
    const t = setup();
    t.server.answer = 'no_answer';
    t.connection.start();
    t.latest().lose();
    await settle();
    t.hide();
    await wait(30);
    const before = t.calls.pings;
    await wait(300);
    expect(t.calls.pings).toBe(before);
    t.server.answer = 'ok';
    t.show();
    await settle();
    expect(t.calls.back).toBe(1);
  });
});

describe('the end of a stream', () => {
  it('logs out without a question when the server says so', () => {
    const t = setup();
    t.connection.start();
    t.latest().emit('hello', {});
    t.latest().emit('bye', { reason: 'logged_out' });
    expect(t.calls.loggedOut).toBe(1);
    expect(t.calls.pings).toBe(0);
    expect(t.latest().closed).toBe(true);
  });

  it('waits for the server when it stops, and connects when it is back', async () => {
    const t = setup();
    t.connection.start();
    t.latest().emit('hello', {});
    t.latest().emit('bye', { reason: 'stopping' });
    t.server.answer = 'no_answer';
    await wait(3);
    expect(t.connection.mode).toBe('offline');
    t.server.answer = 'ok';
    await wait(2);
    expect(t.calls.back).toBe(1);
  });

  it('does nothing more after stop', async () => {
    const t = setup();
    t.connection.start();
    t.latest().lose();
    t.connection.stop();
    await wait(300);
    expect(t.sources).toHaveLength(1);
    expect(vi.getTimerCount()).toBe(0);
  });
});
