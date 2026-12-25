/** @typedef {import('./api/types.js').SetupItem} SetupItem */

/** These two come with one command, so they stand together when both are missing. */
const pair = ['ytdlp', 'deno'];

/**
 * Which card shows which parts: what is missing comes first. Once a card has a place, it keeps it, so that
 * nothing jumps while the user works through the list.
 * @param {SetupItem[]} items
 * @param {string[][]} before
 * @returns {string[][]}
 */
export function arrange(items, before) {
  const placed = new Set(before.flat());
  const present = new Set(items.map((item) => item.id));
  const kept = before.filter((ids) => ids.some((id) => present.has(id)));
  const fresh = items.filter((item) => !placed.has(item.id));
  const missing = fresh.filter((item) => item.state !== 'ready').map((item) => item.id);
  const ready = fresh.filter((item) => item.state === 'ready').map((item) => item.id);
  const together = pair.every((id) => missing.includes(id));
  const cards = [...missing, ...ready]
    .filter((id) => !together || id !== pair[1])
    .map((id) => (together && id === pair[0] ? pair : [id]));
  return cards.length || kept.length !== before.length ? [...kept, ...cards] : before;
}

/** @param {SetupItem[]} items */
export function countRequired(items) {
  const required = items.filter((item) => item.required);
  return { total: required.length, ready: required.filter((item) => item.state === 'ready').length };
}

/**
 * @param {SetupItem} item
 * @returns {string} key of the text for its state
 */
export function setupState({ id, state, required }) {
  if (lowSpace({ id, state, required })) return 'web.setup.state.low';
  return state === 'missing' && !required ? 'web.setup.state.recommended' : `web.setup.state.${state}`;
}

/**
 * A folder that can be used but is too full: the queue waits by itself, so it is not required.
 * @param {Pick<SetupItem, 'id' | 'state' | 'required'>} item
 */
export function lowSpace({ id, state, required }) {
  return id === 'work_dir' && state === 'missing' && !required;
}
