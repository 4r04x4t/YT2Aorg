import { describe, expect, it } from 'vitest';
import {
  formatDateTime,
  formatLength,
  formatMoment,
  formatPercent,
  formatSize,
  formatSpan,
  itemAddress,
  shortAddress,
  webAddress
} from '../../src/lib/format.js';

const plain = (text) => text.replace(/[\u00a0\u202f]/g, ' ');

describe('sizes', () => {
  it.each([
    [0, '0 bytes', '0 bájt'],
    [1, '1 byte', '1 bájt'],
    [999, '999 bytes', '999 bájt'],
    [1000, '1 kB', '1 kB'],
    [157286400, '157 MB', '157 MB'],
    [5242880, '5.2 MB', '5,2 MB'],
    [999_960_000, '1 GB', '1 GB'],
    [21474836480, '21.5 GB', '21,5 GB'],
    [2e15, '2,000 TB', '2000 TB'],
    [-5, '0 bytes', '0 bájt']
  ])('%d bytes', (bytes, en, hu) => {
    expect(plain(formatSize('en', bytes))).toBe(en);
    expect(plain(formatSize('hu', bytes))).toBe(hu);
  });
});

describe('lengths of time', () => {
  it('writes the length of a video like a clock', () => {
    expect(formatLength(754)).toBe('12:34');
    expect(formatLength(7)).toBe('0:07');
    expect(formatLength(3723.4)).toBe('1:02:03');
  });

  it.each([
    [0, '1 second', '1 másodperc'],
    [50, '50 seconds', '50 másodperc'],
    [600, '10 minutes', '10 perc'],
    [3 * 3600, '3 hours', '3 óra'],
    [3 * 86400, '3 days', '3 nap']
  ])('%d seconds in words', (seconds, en, hu) => {
    expect(plain(formatSpan('en', seconds))).toBe(en);
    expect(plain(formatSpan('hu', seconds))).toBe(hu);
  });
});

describe('moments', () => {
  const now = new Date(2026, 11, 23, 12, 0);
  const at = (...parts) => new Date(...parts).toISOString();

  it('are as short as possible', () => {
    expect(plain(formatMoment('en-GB', at(2026, 11, 23, 14, 7), now))).toBe('14:07');
    expect(plain(formatMoment('hu', at(2026, 11, 23, 14, 7), now))).toBe('14:07');
    expect(plain(formatMoment('en-GB', at(2026, 11, 24, 18, 0), now))).toBe('24 Dec, 18:00');
    expect(plain(formatMoment('hu', at(2026, 11, 24, 18, 0), now))).toBe('dec. 24. 18:00');
    expect(formatMoment('en-GB', at(2027, 0, 1, 0, 0), now)).toContain('2027');
  });

  it('have the year in the long form', () => {
    expect(formatDateTime('hu', at(2026, 11, 23, 14, 7))).toContain('2026');
    expect(plain(formatPercent('en', 0.384))).toBe('38%');
  });
});

describe('addresses', () => {
  it('become links only when they lead to a web page', () => {
    expect(webAddress('https://example.org/a?b=1')).toBe('https://example.org/a?b=1');
    for (const bad of [
      'javascript:alert(1)',
      'data:text/html,x',
      'file:///etc/passwd',
      'no link',
      '',
      null
    ]) {
      expect(webAddress(bad)).toBe(null);
    }
  });

  it('of an item belong to archive.org', () => {
    expect(itemAddress('https://archive.org/details/x')).toBe('https://archive.org/details/x');
    expect(itemAddress('https://archive.org.example.net/details/x')).toBe(null);
    expect(itemAddress('http://archive.org/details/x')).toBe(null);
    expect(itemAddress('https://user@archive.org/details/x')).toBe(null);
  });

  it('are shown without what is always the same', () => {
    expect(shortAddress('https://www.youtube.com/@example/')).toBe('youtube.com/@example');
  });
});
