import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { catalogs, languages, splitText, translate, translateCount } from '../../src/lib/i18n.js';

const source = fileURLToPath(new URL('../../src/', import.meta.url));
const code = readdirSync(source, { recursive: true, encoding: 'utf8' })
  .filter((name) => /\.(js|svelte)$/.test(name))
  .map((name) => readFileSync(join(source, name), 'utf8'))
  .join('\n');
const keys = Object.keys(catalogs.en);
const plural = /\.(one|other)$/;

/** Every key in quotes, and the beginnings and ends of keys that are put together from codes. */
const whole = new Set([...code.matchAll(/['"](web\.[\w.]+)['"]/g)].map((match) => match[1]));
const composed = [...code.matchAll(/[`"](web\.[\w.]*)(?:\$\{[^}]+\}|\{[^}]+\})([\w.]*)[`"]/g)].map(
  ([, start = '', end = '']) => [start, end]
);

const isUsed = (key) => {
  const base = key.replace(plural, '');
  return (
    whole.has(key) ||
    whole.has(base) ||
    composed.some(([start, end]) => [key, base].some((name) => name.startsWith(start) && name.endsWith(end)))
  );
};

describe('the catalogs', () => {
  it('have the same keys in every language', () => {
    for (const language of languages) {
      expect(Object.keys(catalogs[language]).sort()).toEqual([...keys].sort());
    }
  });

  it('have the same placeholders in every language', () => {
    const names = (text) => [...text.matchAll(/\{(\w+)\}/g)].map((match) => match[1]).sort();
    for (const key of keys) expect([key, names(catalogs.hu[key])]).toEqual([key, names(catalogs.en[key])]);
  });

  it('contain every key that the page uses', () => {
    const missing = [...whole].filter((key) => !keys.includes(key) && !keys.includes(`${key}.other`));
    // Beginnings of composed keys and names in tables of codes are no keys themselves.
    expect(missing.filter((key) => !keys.some((other) => other.startsWith(`${key}.`)))).toEqual([]);
  });

  it('contain nothing that the page does not use', () => {
    expect(keys.filter((key) => !isUsed(key))).toEqual([]);
  });

  it('have a text for every way a composed key can begin', () => {
    for (const [start, end] of composed) {
      expect([start, keys.some((key) => key.startsWith(start) && key.includes(end))]).toEqual([start, true]);
    }
  });
});

describe('translate', () => {
  it('fills in values and writes numbers as the language does', () => {
    expect(translate('en', 'en-GB', 'web.jobs.retention', { days: 1200 })).toContain('after 1,200 days');
    expect(translate('hu', 'hu-HU', 'web.jobs.retention', { days: 12000 })).toContain('12\u00a0000 nap');
    expect(translate('en', 'en', 'web.job.fact.owner_user', { id: '123456789' })).toContain('123456789');
  });

  it('puts a value in as it is, also when it looks like a placeholder', () => {
    expect(translate('en', 'en', 'web.channels.last_check', { time: '{x} $1' })).toBe('Last check: {x} $1');
  });

  it('refuses an unknown key and a missing value', () => {
    expect(() => translate('en', 'en', 'web.nothing')).toThrow(/web\.nothing/);
    expect(() => translate('en', 'en', 'web.jobs.retention')).toThrow(/days/);
  });

  it('chooses the plural form', () => {
    expect(translateCount('en', 'en', 'web.jobs.new', 1)).toBe('One new job. Show it');
    expect(translateCount('en', 'en', 'web.jobs.new', 2)).toBe('2 new jobs. Show them');
    expect(translateCount('en', 'en', 'web.jobs.new', 0)).toBe('0 new jobs. Show them');
    expect(translateCount('hu', 'hu', 'web.add.preview.videos', 1)).toBe('Egy videó');
    expect(translateCount('hu', 'hu', 'web.add.preview.videos', 5)).toBe('5 videó');
  });

  it('splits a text around one value', () => {
    const [before, after] = splitText('en', 'en', 'web.keys.privacy', 'path');
    expect(before).toMatch(/in $/);
    expect(after).toMatch(/^, a file/);
  });
});
