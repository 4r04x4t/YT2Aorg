/** Units of 1000, as config.yaml and the disks count them. */
const units = ['byte', 'kilobyte', 'megabyte', 'gigabyte', 'terabyte'];

/**
 * @param {string} locale
 * @param {number} bytes
 */
export function formatSize(locale, bytes) {
  let value = Math.max(0, bytes);
  let unit = 0;
  while (value >= 999.5 && unit < units.length - 1) {
    value /= 1000;
    unit += 1;
  }
  const digits = unit === 0 || value >= 100 ? 0 : 1;
  return new Intl.NumberFormat(locale, {
    style: 'unit',
    unit: units[unit],
    // The short form of a byte has no plural: "19 byte".
    unitDisplay: unit === 0 ? 'long' : 'short',
    maximumFractionDigits: digits
  }).format(value);
}

/**
 * Length of a video, for example 3:07 or 1:02:03.
 * @param {number} seconds
 */
export function formatLength(seconds) {
  const whole = Math.max(0, Math.round(seconds));
  const parts = [Math.floor(whole / 3600), Math.floor(whole / 60) % 60, whole % 60];
  if (parts[0] === 0) parts.shift();
  return parts.map((part, index) => (index === 0 ? String(part) : String(part).padStart(2, '0'))).join(':');
}

/**
 * A rough length of time in words. Nobody needs the seconds of an estimate of ten minutes.
 * @param {string} locale
 * @param {number} seconds
 */
export function formatSpan(locale, seconds) {
  /** @type {(value: number, unit: string) => string} */
  const inWords = (value, unit) =>
    new Intl.NumberFormat(locale, {
      style: 'unit',
      unit,
      unitDisplay: 'long',
      maximumFractionDigits: 0
    }).format(value);
  const whole = Math.max(1, Math.round(seconds));
  if (whole < 90) return inWords(whole, 'second');
  const minutes = Math.round(whole / 60);
  if (minutes < 90) return inWords(minutes, 'minute');
  const hours = Math.round(minutes / 60);
  if (hours < 48) return inWords(hours, 'hour');
  return inWords(Math.round(hours / 24), 'day');
}

/**
 * @param {Date} a
 * @param {Date} b
 */
function sameDay(a, b) {
  return a.toDateString() === b.toDateString();
}

/**
 * A moment as short as it can be without becoming unclear: today only the time.
 * @param {string} locale
 * @param {string} iso
 * @param {Date} now
 */
export function formatMoment(locale, iso, now) {
  const at = new Date(iso);
  /** @type {Intl.DateTimeFormatOptions} */
  const options = { hour: 'numeric', minute: '2-digit' };
  if (!sameDay(at, now)) {
    options.month = 'short';
    options.day = 'numeric';
    if (at.getFullYear() !== now.getFullYear()) options.year = 'numeric';
  }
  return new Intl.DateTimeFormat(locale, options).format(at);
}

/**
 * Date and time in full, for texts that say "on …".
 * @param {string} locale
 * @param {string} iso
 */
export function formatDateTime(locale, iso) {
  return new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(iso));
}

/**
 * A day without the time, for dates that are only known roughly. The server counts days in UTC.
 * @param {string} locale
 * @param {string} iso
 */
export function formatDay(locale, iso) {
  return new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeZone: 'UTC' }).format(new Date(iso));
}

/**
 * @param {string} locale
 * @param {number} share from 0 to 1
 */
export function formatPercent(locale, share) {
  return new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 0 }).format(share);
}

/**
 * An address without the part that is the same everywhere.
 * @param {string} url
 */
export function shortAddress(url) {
  return url.replace(/^https?:\/\/(www\.)?/, '').replace(/\/$/, '');
}

/**
 * Only addresses of web pages become links. Anything else, such as javascript:, stays text.
 * @param {string | null | undefined} url
 * @returns {string | null}
 */
export function webAddress(url) {
  if (!url) return null;
  try {
    const { protocol, href } = new URL(url);
    return protocol === 'https:' || protocol === 'http:' ? href : null;
  } catch {
    return null;
  }
}

/**
 * @param {string | null | undefined} url
 * @returns {string | null}
 */
export function itemAddress(url) {
  const address = webAddress(url);
  return address?.startsWith('https://archive.org/') ? address : null;
}
