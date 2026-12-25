// Previews: reading the list, looking links up one after another, queueing.
import { randomUUID } from 'node:crypto';
import { iso, jobId, makeJob } from './data.js';
import { exampleBody } from './fixtures.js';
import { fail } from './respond.js';

const lifetime = 15 * 60;
const link = /^https?:\/\/[^\s]+$/;

/** @param {string} text one link per line, # starts a comment */
export function parseList(text) {
  const lines = text
    .replace(/^\uFEFF/, '')
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line && !line.startsWith('#'));
  return [...new Set(lines)];
}

/** What the site "answers" for an address; the words in it decide. */
function lookUp(api, url) {
  if (!link.test(url)) return { refused: 'unreadable' };
  if (/127\.0\.0\.1|localhost|192\.168\./.test(url)) return { refused: 'unsafe' };
  const known = {
    unavailable: 'unavailable',
    EXAMPLE0011: 'unavailable',
    robot: 'bot_check',
    members: 'members_only',
    age: 'age',
    toomany: 'entries_limit',
    slowlist: 'listing_timeout',
    pausedlist: 'site_paused'
  };
  for (const [word, code] of Object.entries(known)) if (url.includes(word)) return { refused: code };
  if (api.role === 'user' && !url.includes('youtube.com')) return { refused: 'not_allowed' };
  if (url.includes('list=')) return { videos: playlist(url) };
  return { videos: [single(api, url)] };
}

/** The fields of a video about which there is nothing to say. */
const plain = { item_url: null, job_id: null, notes: [] };
const note = (code, params = {}) => [{ code, params }];

/** Everything next to several videos, as the settings of the server ask for it. */
const usualExtras = exampleBody('previews.ready.json').extras;

/** @param {any[]} videos */
function extrasOf(videos) {
  if (videos.some(({ site }) => site.endsWith('twitch.tv'))) {
    return { ...usualExtras, comments: 'off', emotes: true, no_comments: 'site' };
  }
  const [only] = videos;
  if (videos.length > 1 || only.title === 'For adults') return usualExtras;
  if (only.kind === 'live') return { ...usualExtras, comments: 'off', recording: true };
  // The page of an only video was read; an ordinary one has no chat.
  return { ...usualExtras, comment_count: 1840, chat: 'off', no_chat: 'video' };
}

function playlist(url) {
  const count = Number(/list=(\d+)/.exec(url)?.[1] ?? 12);
  return Array.from({ length: count }, (_, index) => ({
    url: `https://www.youtube.com/watch?v=PLAYLIST${String(index).padStart(3, '0')}`,
    title: `Village chronicle, part ${index + 1}`,
    site: 'www.youtube.com',
    kind: 'video',
    checked: false,
    duration_seconds: 300 + index * 17,
    size_bytes: null,
    ...plain
  }));
}

function single(api, url) {
  const site = new URL(url).hostname;
  const video = {
    url,
    title: 'A walk by the river',
    site,
    kind: 'video',
    checked: true,
    duration_seconds: 754,
    size_bytes: 188743680,
    ...plain
  };
  const stream = { kind: 'live', duration_seconds: null, size_bytes: null };
  if (url.includes('EXAMPLE0010')) {
    const notes = note('upcoming', { time: iso(api.now(), 30 * 3600) });
    return { ...video, ...stream, title: 'Evening concert', notes };
  }
  if (url.includes('livenow')) {
    return { ...video, ...stream, title: 'Town council, live', notes: note('live_now') };
  }
  if (url.includes('login')) return { ...video, title: 'For adults', notes: note('access_session_age') };
  if (url.includes('stored')) {
    const item = 'https://archive.org/details/youtube-stored';
    return {
      ...video,
      title: 'Old mill',
      checked: false,
      duration_seconds: null,
      size_bytes: null,
      item_url: item
    };
  }
  if (url.includes('halfway')) return { ...video, title: 'Cut off', job_id: jobId(4) };
  if (url.includes('twitch.tv/videos/')) {
    return { ...video, title: 'Broadcast', notes: note('kept_by_site') };
  }
  if (url.includes('harmful')) return { ...video, title: '<img src=x onerror=alert(1)><b>Bold</b>' };
  return video;
}

function empty(api, id, total) {
  return {
    id,
    state: 'checking',
    links_total: total,
    links_checked: 0,
    links_accepted: 0,
    video_count: 0,
    open_count: 0,
    archived_count: 0,
    archived_unsure: false,
    size_bytes: null,
    duration_seconds: null,
    videos: [],
    videos_more: 0,
    refused: [],
    refused_more: 0,
    collection: api.defaultCollection,
    collection_required: false,
    streams: 'mux',
    extras: null,
    deletion: null,
    site_deletes: false,
    pauses: [],
    expires_at: null
  };
}

const sum = (values) => (values.some((value) => value === null) ? null : values.reduce((a, b) => a + b, 0));

export function startPreview(api, body) {
  if (typeof body?.text !== 'string') return fail(400, 'bad_request', 'text');
  if (body.text.length > 1048576) return fail(413, 'too_large');
  const lines = parseList(body.text);
  if (lines.length === 0) return fail(422, 'links_empty', 'text');
  if (!api.canLookUp()) return fail(503, 'not_ready');
  makeRoom(api);
  const id = api.nextPreviewId ?? randomUUID().replaceAll('-', '');
  api.nextPreviewId = null;
  const preview = { view: empty(api, id, Math.min(lines.length, 50)), lines, answer: null, entries: [] };
  api.previews.set(id, preview);
  return { status: 202, headers: { Location: `/api/v1/previews/${id}` }, body: preview.view };
}

/** At most five previews are open; the oldest one gives way. */
function makeRoom(api) {
  const open = [...api.previews].filter(
    ([, { view, answer }]) => !answer && (view.state === 'ready' || view.state === 'checking')
  );
  for (const [id] of open.slice(0, Math.max(0, open.length - 4))) api.previews.delete(id);
}

/** Looks one more link up. */
export function advancePreview(api, preview) {
  const { view, lines } = preview;
  if (view.state !== 'checking') return;
  const { refused, videos } = lookUp(api, lines[view.links_checked]);
  const next = { ...view, links_checked: view.links_checked + 1 };
  if (refused) {
    const address = lines[view.links_checked].slice(0, 300);
    const params =
      {
        entries_limit: { videos: 50, total: 812, archived: address.includes('some') ? 300 : 0, left: 512 },
        site_paused: { site: 'youtube.com', until: iso(api.now(), 48 * 60) }
      }[refused] ?? {};
    const large = ['entries_limit', 'listing_timeout'].includes(refused) && api.role === 'admin';
    const command = large ? `yt2aorg jobs add --collection opensource_movies '${address}'` : null;
    next.refused = [...view.refused, { link: address, code: refused, params, command }];
  } else {
    next.links_accepted += 1;
    preview.entries.push(...videos);
  }
  if (next.links_checked === next.links_total) finish(api, preview, next);
  preview.view = next;
  api.emit('preview', next);
}

function finish(api, preview, next) {
  const extra = preview.lines.slice(50);
  next.refused.push(
    ...extra.map((text) => ({ link: text, code: 'links_limit', params: { links: 50 }, command: null }))
  );
  next.refused_more = Math.max(0, next.refused.length - 20);
  next.refused = next.refused.slice(0, 20);
  const open = preview.entries.filter((video) => !video.item_url);
  next.state = !preview.entries.length ? 'empty' : open.length ? 'ready' : 'archived';
  next.open_count = open.length;
  next.archived_count = preview.entries.length - open.length;
  if (preview.entries.length) next.extras = extrasOf(preview.entries);
  if (preview.lines.some((line) => line.includes('paused'))) {
    next.pauses = [{ site: 'youtube.com', until: iso(api.now(), 48 * 60) }];
  }
  if (preview.entries.some((video) => video.site.endsWith('twitch.tv'))) {
    next.site_deletes = true;
    next.deletion = {
      started_at: iso(api.now(), -10 * 86_400),
      earliest: iso(api.now(), 4 * 86_400),
      latest: iso(api.now(), 51 * 86_400)
    };
  }
  next.video_count = preview.entries.length;
  next.videos = preview.entries.slice(0, 200);
  next.videos_more = preview.entries.length - next.videos.length;
  next.size_bytes = open.length ? sum(open.map((video) => video.size_bytes)) : null;
  next.duration_seconds = open.length ? sum(open.map((video) => video.duration_seconds)) : null;
  next.collection_required = preview.entries.length > 1 && api.defaultCollection === null;
  next.expires_at = iso(api.now(), lifetime);
}

export function archivePreview(api, id, body) {
  const preview = api.previews.get(id);
  if (!preview) return fail(404, 'not_found');
  if (preview.answer) return { status: 200, body: preview.answer };
  if (preview.view.state !== 'ready') return fail(409, 'preview_not_ready');
  if (Date.parse(preview.view.expires_at) <= api.now()) return fail(410, 'preview_expired');
  const { collection, streams } = body ?? {};
  if (preview.entries.length > 1 && !collection) return fail(422, 'collection_required', 'collection');
  if (collection && !/^[A-Za-z0-9._-]+$/.test(collection)) {
    return fail(422, 'collection_invalid', 'collection');
  }
  const open = api.jobs.filter((job) => job.can_cancel).length;
  if (open >= api.queueLimit) return fail(409, 'queue_limit', null, { limit: api.queueLimit });
  preview.answer = queueEntries(api, preview.entries, { collection, streams });
  return { status: 200, body: preview.answer };
}

function queueEntries(api, entries, choice) {
  const answer = { queued: [], existing: [], existing_other: 0, no_room: 0, not_recorded: 0 };
  Object.assign(answer, { awaited: 0, archived: 0, pauses: [] });
  for (const entry of entries) {
    if (entry.item_url) {
      answer.archived += 1;
      continue;
    }
    if (entry.notes.some(({ code }) => code === 'kept_by_site')) answer.awaited += 1;
    const existing = api.jobs.find((job) => job.url === entry.url && job.can_cancel);
    if (existing) {
      answer.existing.push(api.jobView(existing));
      continue;
    }
    if (api.jobs.filter((job) => job.can_cancel).length >= api.queueLimit) {
      answer.no_room += 1;
      continue;
    }
    const now = api.now();
    const upcoming = entry.notes[0]?.params.time ?? null;
    const job = makeJob(now, api.nextJob, {
      ...choice,
      url: entry.url,
      title: entry.title,
      site: entry.site,
      kind: entry.kind,
      owner: api.owner(),
      next_run_at: upcoming,
      created_at: iso(now),
      updated_at: iso(now)
    });
    job.id = jobId(api.nextJob);
    api.nextJob += 1;
    api.jobs.unshift(job);
    answer.queued.push(api.jobView(job));
    api.emit('job', api.jobView(job));
  }
  const sites = new Set(answer.queued.map((job) => job.site.replace('www.', '')));
  answer.pauses = api.sites.filter(({ site }) => sites.has(site));
  return answer;
}
