import { address, internalTarget, matchRoute } from './router.js';

let path = $state(globalThis.location?.pathname ?? '/');
let search = $state(globalThis.location?.search ?? '');
const route = $derived(matchRoute(path));
const query = $derived(new URLSearchParams(search));

/** How far each visited address was scrolled, for the way back. */
/** @type {Map<string, number>} */
const scrolled = new Map();
let returning = false;
/** A page that was just loaded starts at the top, as the browser does; only later pages take the focus. */
let moved = false;

export const here = {
  get path() {
    return path;
  },
  get route() {
    return route;
  },
  get query() {
    return query;
  },
  get moved() {
    return moved;
  },
  /** @returns {number} where the page was when it was left, if the user came back to it */
  takeScroll() {
    const top = returning ? (scrolled.get(path + search) ?? 0) : 0;
    returning = false;
    return top;
  }
};

function remember() {
  scrolled.set(path + search, window.scrollY);
}

function read() {
  path = window.location.pathname;
  search = window.location.search;
}

/**
 * @param {string} to an address inside the page
 * @param {{replace?: boolean}} [options]
 */
export function navigate(to, { replace = false } = {}) {
  remember();
  returning = false;
  moved = true;
  if (replace) window.history.replaceState(null, '', to);
  else if (to !== path + search) window.history.pushState(null, '', to);
  read();
}

/**
 * Changes one value of the address without a new page.
 * @param {Record<string, string | null>} changes
 */
export function changeQuery(changes) {
  const values = { ...Object.fromEntries(query), ...changes };
  window.history.replaceState(null, '', address(path, values));
  read();
}

/** Listens to links and to the buttons of the browser. @returns {() => void} */
export function startRouter() {
  /** @param {MouseEvent} event */
  const click = (event) => {
    const link = event.target instanceof Element ? event.target.closest('a') : null;
    const to = internalTarget(event, link, window.location);
    if (to === null) return;
    event.preventDefault();
    navigate(to);
  };
  const pop = () => {
    remember();
    returning = true;
    moved = true;
    read();
  };
  window.history.scrollRestoration = 'manual';
  document.addEventListener('click', click);
  window.addEventListener('popstate', pop);
  return () => {
    document.removeEventListener('click', click);
    window.removeEventListener('popstate', pop);
  };
}
