// Channels: adding, changing and the rules for their settings.
import { randomUUID } from 'node:crypto';
import { iso, makeChannel, makeVideos, settleChannel } from './data.js';
import { fail, nothing, ok } from './respond.js';

const sections = ['videos', 'shorts', 'streams', 'playlists', 'podcasts', 'releases', 'courses', 'posts'];
const cron = /^(\S+\s+){4}\S+$/;
const field = /^[\d*/,-]+$/;
const clock = /^([01]\d|2[0-3]):[0-5]\d$/;

const validCron = (text) => cron.test(text) && text.split(/\s+/).every((part) => field.test(part));
const validNumber = (value) => Number.isInteger(value) && value >= 0;

function validQuiet({ quiet_from: from, quiet_to: to }) {
  if (from === null && to === null) return true;
  return from !== to && [from, to].every((value) => clock.test(value ?? ''));
}

/** @returns {object | null} the refusal of the first wrong field */
function check(api, options) {
  const { collection, interval_seconds: interval } = options;
  if (!collection) return fail(422, 'collection_required', 'collection');
  if (!/^[A-Za-z0-9._-]+$/.test(collection)) return fail(422, 'collection_invalid', 'collection');
  if (!options.sections.length || options.sections.some((name) => !sections.includes(name))) {
    return fail(422, 'channel_sections', 'sections');
  }
  if (options.cron !== null && !validCron(options.cron)) return fail(422, 'channel_cron', 'cron');
  if (api.role === 'user' && interval !== null && interval < 300) {
    return fail(422, 'channel_interval', 'interval_seconds', { minutes: 5 });
  }
  if (!validQuiet(options)) return fail(422, 'channel_quiet', 'quiet_from');
  for (const name of ['delay_seconds', 'daily_videos', 'daily_bytes']) {
    if (!validNumber(options[name])) return fail(422, 'channel_number', name);
  }
  return null;
}

export function listChannels(api, query) {
  const limit = Number(query.get('limit') ?? 50);
  const offset = Number(query.get('offset') ?? 0);
  const channels = api.ownChannels();
  return ok({
    channels: channels.slice(offset, offset + limit),
    has_more: channels.length > offset + limit
  });
}

export function requestChannel(api, body) {
  let address;
  try {
    address = new URL(body.url);
  } catch {
    return fail(422, 'channel_link', 'url');
  }
  if (!/^https?:$/.test(address.protocol)) return fail(422, 'channel_link', 'url');
  const refused = check(api, body);
  if (refused) return refused;
  if (!api.canLookUp()) return fail(503, 'not_ready');
  const id = api.nextRequestId ?? randomUUID().replaceAll('-', '');
  api.nextRequestId = null;
  const request = { id, state: 'checking', channel: null, created: false, error: null };
  api.requests.set(id, { view: request, options: body, age: 0 });
  return { status: 202, headers: { Location: `/api/v1/channel-requests/${id}` }, body: request };
}

/** What a word in the link leads to: code and field, as the server names them. */
const failures = {
  robot: ['channel_bot_check', null],
  slow: ['channel_timeout', null],
  unknown: ['channel_unknown', 'url'],
  watch: ['channel_link', 'url']
};

/** Ends a lookup that is under way. */
export function finishRequest(api, request) {
  const { options, view } = request;
  const word = Object.keys(failures).find((name) => options.url.includes(name));
  if (word) {
    const [code, wrong] = failures[word];
    request.view = { ...view, state: 'failed', error: { code, field: wrong, params: {} } };
  } else if (options.url.includes('someone')) {
    request.view = { ...view, state: 'done' };
  } else {
    const existing = api.channels.find((channel) => channel.handle === options.url);
    request.view = { ...view, state: 'done', created: !existing, channel: existing ?? create(api, options) };
  }
  api.emit('channel_request', request.view);
}

function create(api, options) {
  const { url, ...settings } = options;
  const now = api.now();
  const channel = makeChannel(now, api.nextChannel, {
    ...settings,
    videos: { waiting: 0, streams: 0, members: 0, unavailable: 0, over_limit: 0 },
    owner: api.owner(),
    last_checked_at: null,
    next_check_at: iso(now, 300),
    created_at: iso(now)
  });
  // Known by the address that was typed; not part of any answer.
  Object.defineProperty(channel, 'handle', { value: url });
  api.nextChannel += 1;
  api.channels.unshift(channel);
  api.emit('refresh', { topics: ['channels', 'overview'] });
  return channel;
}

export function changeChannel(api, channel, body) {
  const next = { ...channel, ...body };
  if (body.interval_seconds) next.cron = null;
  if (body.cron) next.interval_seconds = null;
  if (body.interval_seconds && body.cron) return fail(422, 'channel_cron', 'cron');
  if (body.interval_seconds === null && !body.cron) next.interval_seconds = channel.interval_seconds;
  if (body.cron === null && !body.interval_seconds) next.cron = channel.cron;
  const refused = check(api, next);
  if (refused) return refused;
  Object.assign(channel, next);
  return ok(settleChannel(channel));
}

export function pauseChannel(channel, paused) {
  channel.paused = paused;
  return ok(settleChannel(channel));
}

export function removeChannel(api, channel) {
  api.channels = api.channels.filter((other) => other !== channel);
  api.emit('refresh', { topics: ['channels'] });
  return nothing();
}

export function channelVideos(api, channel) {
  if (channel.last_checked_at === null) return ok({ videos: [], has_more: false });
  return ok({ videos: api.videos ?? makeVideos(api.now()), has_more: false });
}
