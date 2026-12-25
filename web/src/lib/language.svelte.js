import {
  formatDateTime,
  formatDay,
  formatLength,
  formatMoment,
  formatPercent,
  formatSize,
  formatSpan
} from './format.js';
import { hasText, isLanguage, loadLanguage, splitText, translate, translateCount } from './i18n.js';

/** @typedef {import('./i18n.js').Language} Language */
/** @typedef {import('./i18n.js').TextParams} TextParams */

const storageKey = 'yt2aorg-language';

/** The choice is only a convenience, so a browser without storage works too. */
function readChoice() {
  try {
    return globalThis.localStorage.getItem(storageKey);
  } catch {
    return null;
  }
}

/** @param {Language} language */
function keepChoice(language) {
  try {
    globalThis.localStorage.setItem(storageKey, language);
  } catch {
    // Nothing is lost: the session on the server knows the language too.
  }
}

/** @returns {readonly string[]} */
function browserLocales() {
  return globalThis.navigator?.languages ?? ['en'];
}

/** @param {string} locale */
const languageOf = (locale) => locale.toLowerCase().split('-')[0];

/** @returns {Language} */
function browserLanguage() {
  return browserLocales().map(languageOf).find(isLanguage) ?? 'en';
}

/** @type {Language} */
let current = $state('en');
/** Somebody with an English browser in Hungary reads dates as the browser says. */
const locale = $derived(browserLocales().find((name) => languageOf(name) === current) ?? current);

export const language = {
  get current() {
    return current;
  },
  /** True when the user chose a language in this browser. */
  get chosen() {
    return isLanguage(readChoice());
  }
};

/**
 * Loads the texts that the page begins with: those of the last choice, or of the browser.
 * @returns {Promise<boolean>} false when there are none
 */
export async function startLanguage() {
  const stored = readChoice();
  const first = isLanguage(stored) ? stored : browserLanguage();
  if (await loadLanguage(first)) current = first;
  else if (!(await loadLanguage(current))) return false;
  return true;
}

/** @param {Language} next */
export async function chooseLanguage(next) {
  if (!(await loadLanguage(next))) return;
  current = next;
  keepChoice(next);
}

/**
 * The text for a key in the language of the page.
 * @param {string} key
 * @param {TextParams} [params]
 */
export function t(key, params) {
  return translate(current, locale, key, params);
}

/**
 * The text for a number of things.
 * @param {string} key
 * @param {number} count
 * @param {TextParams} [params]
 */
export function n(key, count, params) {
  return translateCount(current, locale, key, count, params);
}

/**
 * The two halves of a text around one value.
 * @param {string} key
 * @param {string} name
 * @param {TextParams} [params]
 */
export function around(key, name, params) {
  return splitText(current, locale, key, name, params);
}

export { hasText };

/** @param {number} bytes */
export const size = (bytes) => formatSize(locale, bytes);
/** @param {number} seconds */
export const span = (seconds) => formatSpan(locale, seconds);
/** @param {number} share */
export const percent = (share) => formatPercent(locale, share);
/** @param {string} iso */
export const moment = (iso) => formatMoment(locale, iso, new Date());
/** @param {string} iso */
export const day = (iso) => formatDay(locale, iso);
/** @param {string} iso */
export const dateTime = (iso) => formatDateTime(locale, iso);
export const length = formatLength;

/**
 * A sentence after a colon goes on in lower case, unless it begins with a name.
 * @param {string} text
 */
export function afterColon(text) {
  return /^(A|Az|The) /.test(text) ? text.charAt(0).toLowerCase() + text.slice(1) : text;
}
