/** @typedef {{name: string, params: Record<string, string>}} Route */

/** @type {readonly (readonly [string, RegExp])[]} */
const routes = [
  ['login', /^\/login$/],
  ['setup', /^\/setup$/],
  ['overview', /^\/$/],
  ['add', /^\/add$/],
  ['jobs', /^\/jobs$/],
  ['job', /^\/jobs\/(?<id>[^/]+)$/],
  ['channels', /^\/channels$/],
  ['channel_new', /^\/channels\/new$/],
  ['channel', /^\/channels\/(?<id>[^/]+)$/],
  ['settings', /^\/settings$/],
  ['keys', /^\/settings\/archive-keys$/],
  ['routes', /^\/settings\/routes$/]
];

/**
 * @param {string} pathname
 * @returns {Route}
 */
export function matchRoute(pathname) {
  const path = pathname.length > 1 ? pathname.replace(/\/+$/, '') || '/' : pathname;
  for (const [name, pattern] of routes) {
    const match = pattern.exec(path);
    if (match) return { name, params: decodeAll(match.groups ?? {}) };
  }
  return { name: 'missing', params: {} };
}

/** @param {Record<string, string>} groups */
function decodeAll(groups) {
  return Object.fromEntries(Object.entries(groups).map(([name, value]) => [name, decode(value)]));
}

/** @param {string} value */
function decode(value) {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

/**
 * Builds an address from a path and the values that are set.
 * @param {string} path
 * @param {Record<string, string | null | undefined>} [query]
 */
export function address(path, query = {}) {
  const search = new URLSearchParams();
  for (const [name, value] of Object.entries(query)) if (value) search.set(name, value);
  const text = search.toString();
  return text ? `${path}?${text}` : path;
}

/**
 * Decides whether a click on a link stays inside the page.
 * @param {{button: number, defaultPrevented: boolean, metaKey: boolean, ctrlKey: boolean, shiftKey: boolean, altKey: boolean}} click
 * @param {{href: string, target: string, download: string} | null} link
 * @param {{origin: string, pathname: string, search: string}} here
 * @returns {string | null} where to go, or null to leave the click to the browser
 */
export function internalTarget(click, link, here) {
  if (!link || click.defaultPrevented || click.button !== 0) return null;
  if (click.metaKey || click.ctrlKey || click.shiftKey || click.altKey) return null;
  if ((link.target && link.target !== '_self') || link.download) return null;
  const to = new URL(link.href);
  if (to.origin !== here.origin) return null;
  if (to.hash && to.pathname === here.pathname && to.search === here.search) return null;
  return to.pathname + to.search;
}
