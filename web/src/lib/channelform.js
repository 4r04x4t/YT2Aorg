import { chosenCollection } from './collection.js';

/** @typedef {import('./api/types.js').ChannelSettings} ChannelSettings */

export const allSections = [
  'videos',
  'shorts',
  'streams',
  'playlists',
  'podcasts',
  'releases',
  'courses',
  'posts'
];

const twitchSections = ['broadcasts', 'highlights', 'uploads', 'clips'];

/** @param {string} url also while it is being typed */
export const onTwitch = (url) => /^\s*(https?:\/\/)?([a-z0-9-]+\.)*twitch\.tv(\/|$)/i.test(url);

/**
 * The sections that the site behind an address has.
 * @param {string} url
 */
export const sectionsOf = (url) => (onTwitch(url) ? twitchSections : allSections);

/**
 * Selects the usual sections of another site after its address was typed.
 * @param {string} url
 * @param {string[]} chosen
 */
export function fittingSections(url, chosen) {
  const fitting = chosen.filter((name) => sectionsOf(url).includes(name));
  if (fitting.length || !chosen.length) return fitting;
  return onTwitch(url) ? ['broadcasts'] : [...usual.sections];
}

/** The intervals with a text of their own, in seconds. */
/** @type {readonly (readonly [string, number])[]} */
export const intervals = [
  ['m15', 900],
  ['h1', 3600],
  ['h6', 21_600],
  ['d1', 86_400]
];

const gigabyte = 1e9;
const hour = 3600;

/**
 * What the fields of the form hold. Numbers stay text until they are sent, because somebody may be typing.
 * @typedef {object} Draft
 * @property {string} url
 * @property {string} collection
 * @property {string[]} sections
 * @property {boolean} backfill
 * @property {boolean} auto
 * @property {string} rhythm seconds, or cron
 * @property {string} cron
 * @property {string} from
 * @property {string} to
 * @property {string | number} delay hours
 * @property {string | number} videos
 * @property {string | number} data in GB
 * @property {ChannelSettings['chat']} chat
 * @property {ChannelSettings['comments']} comments
 */

/** @type {ChannelSettings} */
const usual = {
  collection: '',
  auto: true,
  sections: ['videos', 'shorts', 'streams'],
  interval_seconds: 900,
  cron: null,
  quiet_from: null,
  quiet_to: null,
  delay_seconds: 0,
  daily_videos: 0,
  daily_bytes: 0,
  backfill: false,
  chat: '',
  comments: ''
};

/**
 * @param {ChannelSettings & {url?: string}} [settings]
 * @param {string | null} [collection] the default of the server
 * @returns {Draft}
 */
export function draftOf(settings = usual, collection = null) {
  return {
    url: settings.url ?? '',
    collection: settings.collection || collection || '',
    sections: [...settings.sections],
    backfill: settings.backfill,
    auto: settings.auto,
    rhythm: settings.cron ? 'cron' : String(settings.interval_seconds ?? 900),
    cron: settings.cron ?? '',
    from: settings.quiet_from ?? '',
    to: settings.quiet_to ?? '',
    delay: String(round(settings.delay_seconds / hour)),
    videos: String(settings.daily_videos),
    data: String(round(settings.daily_bytes / gigabyte)),
    chat: settings.chat,
    comments: settings.comments
  };
}

/** @param {number} value */
const round = (value) => Math.round(value * 1000) / 1000;

/** @param {string | number} text an empty field means 0 */
function number(text) {
  const value = Number(String(text).trim().replace(',', '.'));
  return Number.isFinite(value) && value >= 0 ? value : null;
}

/**
 * @param {Draft} draft
 * @returns {ChannelSettings & {url: string}} wrong numbers become 0; look at problemsOf first
 */
export function settingsOf(draft) {
  const cron = draft.rhythm === 'cron';
  return {
    url: draft.url.trim(),
    collection: chosenCollection('own', draft.collection, null).collection ?? '',
    auto: draft.auto,
    sections: sectionsOf(draft.url).filter((name) => draft.sections.includes(name)),
    interval_seconds: cron ? null : Number(draft.rhythm),
    cron: cron ? draft.cron.trim() : null,
    quiet_from: draft.from || null,
    quiet_to: draft.to || null,
    delay_seconds: Math.round((number(draft.delay) ?? 0) * hour),
    daily_videos: Math.floor(number(draft.videos) ?? 0),
    daily_bytes: Math.round((number(draft.data) ?? 0) * gigabyte),
    backfill: draft.backfill,
    chat: draft.chat,
    comments: draft.comments
  };
}

/**
 * Finds what the server would refuse anyway, next to the field and without a trip.
 * @param {Draft} draft
 * @param {boolean} isNew
 * @returns {Record<string, string>} name of the field in the API → key of the text
 */
export function problemsOf(draft, isNew) {
  /** @type {Record<string, string>} */
  const problems = {};
  if (isNew && !draft.url.trim()) problems.url = 'web.form.error.link';
  if (!draft.collection.trim()) problems.collection = 'web.form.error.collection';
  else {
    const { problem } = chosenCollection('own', draft.collection, null);
    if (problem) problems.collection = problem;
  }
  if (!draft.sections.length) problems.sections = 'web.form.error.sections';
  if (draft.rhythm === 'cron' && draft.cron.trim().split(/\s+/).length !== 5) {
    problems.cron = 'web.form.error.cron';
  }
  const { from, to } = draft;
  if (Boolean(from) !== Boolean(to) || (from && from === to)) problems.quiet_from = 'web.form.error.quiet';
  if (number(draft.delay) === null) problems.delay_seconds = 'web.form.error.number';
  if (number(draft.videos) === null) problems.daily_videos = 'web.form.error.number';
  if (number(draft.data) === null) problems.daily_bytes = 'web.form.error.number';
  return problems;
}

/**
 * Brings a form up to date after a change elsewhere. What the user has not touched shows the new value.
 * @param {Draft} draft what the form holds; it is changed
 * @param {Draft} before what it held when it was opened, or after the last call
 * @param {Draft} now
 */
export function rebase(draft, before, now) {
  const names = /** @type {(keyof Draft)[]} */ (Object.keys(now));
  const untouched = names.filter((name) => JSON.stringify(draft[name]) === JSON.stringify(before[name]));
  Object.assign(draft, Object.fromEntries(untouched.map((name) => [name, now[name]])));
}

/**
 * Only what the user changed is sent, so that a change made elsewhere meanwhile is not undone.
 * @param {ChannelSettings} before what the form showed, and not what the server has by now
 * @param {ChannelSettings & {url: string}} after
 * @returns {Partial<ChannelSettings>}
 */
export function changesOf(before, after) {
  const names = /** @type {(keyof ChannelSettings)[]} */ (Object.keys(usual));
  const changed = names.filter((name) => JSON.stringify(before[name]) !== JSON.stringify(after[name]));
  // The server clears the other one of these two by itself.
  const meant = changed.filter(
    (name) => !(['interval_seconds', 'cron'].includes(name) && after[name] === null)
  );
  return Object.fromEntries(meant.map((name) => [name, after[name]]));
}
