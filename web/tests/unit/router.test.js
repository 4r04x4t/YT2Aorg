import { describe, expect, it } from 'vitest';
import { address, internalTarget, matchRoute } from '../../src/lib/router.js';

describe('matchRoute', () => {
  it.each([
    ['/', 'overview', {}],
    ['/login', 'login', {}],
    ['/setup', 'setup', {}],
    ['/add', 'add', {}],
    ['/jobs', 'jobs', {}],
    ['/jobs/', 'jobs', {}],
    ['/jobs/5eed', 'job', { id: '5eed' }],
    ['/channels', 'channels', {}],
    ['/channels/new', 'channel_new', {}],
    ['/channels/UC%20x', 'channel', { id: 'UC x' }],
    ['/channels/%E0%A4%A', 'channel', { id: '%E0%A4%A' }],
    ['/settings', 'settings', {}],
    ['/settings/archive-keys', 'keys', {}],
    ['/settings/routes', 'routes', {}],
    ['/settings/other', 'missing', {}],
    ['/jobs/a/b', 'missing', {}]
  ])('%s', (path, name, params) => {
    expect(matchRoute(path)).toEqual({ name, params: expect.objectContaining(params) });
  });
});

it('address leaves out empty values and encodes the others', () => {
  expect(address('/jobs', { view: 'queue', q: '', state: null })).toBe('/jobs?view=queue');
  expect(address('/jobs', { q: 'a&b=c' })).toBe('/jobs?q=a%26b%3Dc');
  expect(address('/jobs')).toBe('/jobs');
});

describe('internalTarget', () => {
  const here = { origin: 'http://127.0.0.1:8091', pathname: '/jobs', search: '' };
  const click = {
    button: 0,
    defaultPrevented: false,
    metaKey: false,
    ctrlKey: false,
    shiftKey: false,
    altKey: false
  };
  const link = (href, more = {}) => ({ href, target: '', download: '', ...more });

  it('takes ordinary clicks on own addresses', () => {
    expect(internalTarget(click, link('http://127.0.0.1:8091/jobs?view=history'), here)).toBe(
      '/jobs?view=history'
    );
    expect(internalTarget(click, link('http://127.0.0.1:8091/add#x'), here)).toBe('/add');
  });

  it('leaves everything else to the browser', () => {
    const own = link('http://127.0.0.1:8091/add');
    expect(internalTarget(click, null, here)).toBe(null);
    expect(internalTarget(click, link('https://archive.org/'), here)).toBe(null);
    expect(internalTarget(click, link('http://127.0.0.1:9000/add'), here)).toBe(null);
    expect(internalTarget(click, link('http://127.0.0.1:8091/jobs#content'), here)).toBe(null);
    expect(internalTarget(click, link(own.href, { target: '_blank' }), here)).toBe(null);
    expect(internalTarget(click, link(own.href, { download: 'x' }), here)).toBe(null);
    for (const key of ['metaKey', 'ctrlKey', 'shiftKey', 'altKey', 'defaultPrevented']) {
      expect(internalTarget({ ...click, [key]: true }, own, here)).toBe(null);
    }
    expect(internalTarget({ ...click, button: 1 }, own, here)).toBe(null);
  });
});
