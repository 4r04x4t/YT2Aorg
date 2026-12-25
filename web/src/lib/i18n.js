/** @typedef {'en' | 'hu'} Language */
/** @typedef {Record<string, string>} Catalog */
/** @typedef {Record<string, string | number>} TextParams */

/** Every language is a file of its own, so that nobody loads the texts of the others. */
/** @type {Record<Language, () => Promise<{default: Catalog}>>} */
const files = {
  en: () => import('../../../internal/core/i18n/locales/en.web.json'),
  hu: () => import('../../../internal/core/i18n/locales/hu.web.json')
};

/** The texts that are loaded. */
/** @type {Partial<Record<Language, Catalog>>} */
export const catalogs = {};

/** @type {readonly Language[]} */
export const languages = ['en', 'hu'];

/**
 * @param {Language} language
 * @returns {Promise<boolean>} false when its texts could not be loaded, for example without a connection
 */
export async function loadLanguage(language) {
  try {
    catalogs[language] ??= (await files[language]()).default;
    return true;
  } catch {
    return false;
  }
}

/**
 * @param {unknown} value
 * @returns {value is Language}
 */
export function isLanguage(value) {
  return value === 'en' || value === 'hu';
}

/**
 * A mistake in a text is an error while we develop and test. In the shipped page the key or the
 * placeholder is shown instead: an ugly word is better than an empty page.
 * @param {string} message
 * @param {string} fallback
 */
function mistake(message, fallback) {
  if (!import.meta.env.PROD) throw new Error(message);
  return fallback;
}

/**
 * Says whether a text exists, for keys that come from the server.
 * @param {string} key
 */
export function hasText(key) {
  // All of them have the same keys.
  return Object.values(catalogs).some((catalog) => Object.hasOwn(catalog, key));
}

/**
 * @param {Language} language
 * @param {string} locale for numbers, for example hu-HU
 * @param {string} key
 * @param {TextParams} [params] numbers are written as in the language; strings stay as they are
 */
export function translate(language, locale, key, params = {}) {
  const text = catalogs[language]?.[key];
  if (text === undefined) return mistake(`unknown text ${key} in ${language}`, key);
  return text.replace(/\{(\w+)\}/g, (placeholder, name) => {
    const value = params[name];
    if (value === undefined) return mistake(`text ${key} needs ${placeholder}`, placeholder);
    return typeof value === 'number' ? new Intl.NumberFormat(locale).format(value) : value;
  });
}

/**
 * @param {Language} language
 * @param {string} locale
 * @param {string} key without the plural form
 * @param {number} count
 * @param {TextParams} [params]
 */
export function translateCount(language, locale, key, count, params = {}) {
  const form = new Intl.PluralRules(language).select(count);
  const full = hasText(`${key}.${form}`) ? `${key}.${form}` : `${key}.other`;
  return translate(language, locale, full, { count, ...params });
}

/**
 * Splits a text at one placeholder, so that the value can stand in an element of its own.
 * @param {Language} language
 * @param {string} locale
 * @param {string} key
 * @param {string} name
 * @param {TextParams} [params] the other values
 * @returns {[string, string]}
 */
export function splitText(language, locale, key, name, params = {}) {
  const mark = '\u0000';
  const [before = '', after = ''] = translate(language, locale, key, { ...params, [name]: mark }).split(mark);
  return [before, after];
}
