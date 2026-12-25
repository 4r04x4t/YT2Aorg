import { formatLength } from './format.js';

/** @typedef {import('./api/types.js').Job} Job */
/** @typedef {import('./api/types.js').JobExtras} JobExtras */
/** @typedef {import('./api/types.js').ExtraGap} ExtraGap */

/**
 * One sentence: the key of a text and its values. A reason is the key of a text that goes into it.
 * @typedef {{key: string, params?: Record<string, string | number>, reason?: string}} Line
 */

/** @param {ExtraGap[]} gaps @param {'comments' | 'chat'} extra @returns {Line[]} */
const gapLines = (gaps, extra) =>
  gaps
    .filter((gap) => gap.extra === extra)
    .map(({ gap, reason }) => ({
      key: `web.job.extras.gap.${gap}`,
      reason: `web.job.extras.reason.${reason}`
    }));

/** @param {JobExtras['plan']} plan @returns {Line[]} */
function plannedComments({ comments, comment_limits: limits }) {
  if (comments === 'off') return [{ key: 'web.add.extras.comments.off' }];
  return [
    { key: `web.add.extras.comments.${comments}` },
    { key: 'web.add.extras.comments_help', params: { limit: limits[comments] } }
  ];
}

/** @param {JobExtras['plan']} plan @returns {Line[]} */
function plannedChat({ chat, emotes }) {
  if (chat !== 'messages+avatars') return [{ key: `web.add.extras.chat.${chat}` }];
  return [{ key: `web.add.extras.chat.${emotes ? 'emotes' : 'avatars'}` }];
}

/** @param {NonNullable<import('./api/types.js').HeldComments>} found @returns {Line[]} */
function heldComments({ count, total, cut }) {
  /** @type {Line[]} */
  const lines = [
    cut && total && total > count
      ? { key: 'web.job.extras.saved_of', params: { count, total } }
      : { key: 'web.job.extras.saved', params: { count } }
  ];
  // Fetching that has ended early is a gap with a reason of its own.
  if (cut && cut !== 'stopped') lines.push({ key: `web.job.extras.cut.${cut === 'size' ? 'limit' : cut}` });
  return lines;
}

/** @param {NonNullable<import('./api/types.js').HeldChat>} found @returns {Line[]} */
function heldChat({
  events,
  last_seconds: last,
  length_seconds: whole,
  avatars,
  emotes,
  missing_pictures: missing
}) {
  /** @type {Line[]} */
  const lines = [{ key: 'web.job.extras.saved', params: { count: events } }];
  // A site can end a replay early without saying so; only these two times show it.
  if (last && whole) {
    lines.push({
      key: 'web.job.extras.last',
      params: { last: formatLength(last), length: formatLength(whole) }
    });
  }
  if (avatars || emotes) lines.push({ key: `web.job.extras.with.${emotes ? 'emotes' : 'avatars'}` });
  if (missing) lines.push({ key: 'web.job.extras.pictures', params: { count: missing } });
  return lines;
}

/**
 * What the item of a finished job holds of one extra, and what it lacks.
 * @param {JobExtras} extras
 * @param {'comments' | 'chat'} extra
 * @returns {Line[]}
 */
function finished({ plan, held, gaps }, extra) {
  if (plan[extra] === 'off') return [{ key: 'web.job.extras.off' }];
  const missing = gapLines(gaps, extra);
  if (extra === 'comments' && held?.comments) return [...heldComments(held.comments), ...missing];
  if (extra === 'chat' && held?.chat) return [...heldChat(held.chat), ...missing];
  // An older version did not note what it archived.
  if (missing.length || !held) return missing;
  return [{ key: `web.add.extras.no_${extra}.video` }];
}

/**
 * What is archived next to the video of a job: what was chosen, and after the end what is there and what
 * is missing.
 * @param {Job} job
 * @returns {{label: string, lines: Line[]}[]}
 */
export function extrasRows({ state, extras }) {
  if (!extras || ['skipped', 'cancelled'].includes(state)) return [];
  const { plan, held, gaps } = extras;
  const done = state === 'done';
  if (done && !held && !gaps.length) return [];
  /** @type {{label: string, lines: Line[]}[]} */
  const rows = [];
  if (!plan.recording) {
    const planned = done ? finished(extras, 'comments') : plannedComments(plan);
    rows.push({
      label: 'web.add.extras.comments',
      lines: plan.no_comments ? [{ key: `web.add.extras.no_comments.${plan.no_comments}` }] : planned
    });
  }
  const chat = done ? finished(extras, 'chat') : plannedChat(plan);
  rows.push({
    label: 'web.add.extras.chat',
    lines: plan.no_chat ? [{ key: `web.add.extras.no_chat.${plan.no_chat}` }] : chat
  });
  return rows.filter(({ lines }) => lines.length);
}
