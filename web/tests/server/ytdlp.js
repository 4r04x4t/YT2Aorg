// A yt-dlp that knows only the videos of the test: node ytdlp.js <folder> [arguments of yt-dlp].
// <folder>/site.json describes them. A file <folder>/hold-<id> stops the download of a video at 40 %.
// Every run that asks the site adds its link to <folder>/runs.
import { appendFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { setTimeout } from 'node:timers/promises';

const [folder, ...args] = process.argv.slice(2);
const after = (name) => args[args.indexOf(name) + 1];
const all = (name) => args.filter((_, at) => args[at - 1] === name);
const print = (line) => process.stdout.write(`${line}\n`);

/** @returns {{videos: Record<string, any>, channels: Record<string, any>}} */
const site = () => JSON.parse(readFileSync(join(folder, 'site.json'), 'utf8'));

function fail(text) {
  process.stderr.write(`ERROR: ${text}\n`);
  process.exit(1);
}

function info(id, video) {
  const page = `https://www.youtube.com/watch?v=${id}`;
  const channel = video.channel ?? 'UCExample0Channel0000000';
  return {
    _type: 'video',
    id,
    display_id: id,
    extractor: 'youtube',
    extractor_key: 'Youtube',
    title: video.title,
    webpage_url: page,
    original_url: page,
    uploader: 'Example channel',
    channel: 'Example channel',
    channel_id: channel,
    channel_url: `https://www.youtube.com/channel/${channel}`,
    upload_date: '20261201',
    description: 'Made up for a test.',
    availability: video.availability ?? 'public',
    age_limit: 0,
    comment_count: video.comments,
    live_status: 'not_live',
    duration: video.duration,
    requested_formats: [
      { format_id: '137', ext: 'mp4', filesize: video.bytes },
      { format_id: '140', ext: 'm4a', filesize: 1000 }
    ],
    ext: 'mp4'
  };
}

/** @returns {{id: string, video: any} | null} */
function videoOf(url) {
  const id = new URL(url).searchParams.get('v') ?? '';
  const video = site().videos[id];
  if (video?.fail) fail(`[youtube] ${id}: ${video.fail}`);
  // This one opens only with the cookies of an account.
  if (video?.locked && !args.includes('--cookies')) fail(`[youtube] ${id}: ${video.locked}`);
  return video ? { id, video } : null;
}

function listing(url) {
  const found = videoOf(url);
  if (found) return info(found.id, found.video);
  const { channels, videos } = site();
  const [, name, section = 'videos'] =
    /\/(?:channel\/)?(@?[\w-]+)(?:\/(\w+))?$/.exec(new URL(url).pathname) ?? [];
  const [id, channel] =
    Object.entries(channels).find(([key, { handle }]) => key === name || handle === name) ?? [];
  if (!channel) return fail(`[youtube] ${url}: Video unavailable`);
  if (section !== 'videos') return fail(`[youtube:tab] ${name}: This channel does not have a ${section} tab`);
  const entries = channel.videos.map((video) => ({
    _type: 'url',
    ie_key: 'Youtube',
    id: video,
    url: `https://www.youtube.com/watch?v=${video}`,
    title: videos[video].title
  }));
  return { _type: 'playlist', id, channel_id: id, extractor: 'youtube:tab', webpage_url: url, entries };
}

/** Fills in the parts of yt-dlp's templates that the program uses. */
function fill(template, values) {
  return template.replace(/%\(([^)]+)\)[sj]/g, (_, name) => {
    if (!(name in values)) fail(`the test does not know %(${name})`);
    return values[name];
  });
}

async function download(url) {
  const found = videoOf(url);
  if (!found) return fail(`[youtube] ${url}: Video unavailable`);
  const { id, video } = found;
  const file = join(after('-P'), `${id}.mp4`);
  const report = (key) =>
    all('--print')
      .find((template) => template.startsWith(`${key}:`))
      .slice(key.length + 1);
  const formats = info(id, video).requested_formats;
  const names = {
    filename: JSON.stringify(file),
    filepath: JSON.stringify(file),
    'requested_formats.:.{format_id,ext}': JSON.stringify(
      formats.map(({ format_id, ext }) => ({ format_id, ext }))
    )
  };
  print(fill(report('before_dl'), names));
  for (let part = 1; part <= 10; part++) {
    const done = Math.round((video.bytes * part) / 10);
    print(
      fill(after('--progress-template').replace(/^download:/, ''), {
        'progress.status': part < 10 ? 'downloading' : 'finished',
        'progress.downloaded_bytes': done,
        'progress.total_bytes': video.bytes,
        'progress.total_bytes_estimate': 'NA',
        'progress.speed': 2_000_000,
        'progress.eta': 10 - part,
        'info.format_id': 137
      })
    );
    await setTimeout(video.pause ?? 60);
    while (part === 4 && existsSync(join(folder, `hold-${id}`))) await setTimeout(50);
  }
  writeFileSync(file, Buffer.alloc(video.bytes, id));
  writeFileSync(join(after('-P'), `${id}.info.json`), JSON.stringify(info(id, video)));
  writeFileSync(join(after('-P'), `${id}.description`), 'Made up for a test.');
  print(fill(report('after_move'), names));
}

/** The run that fetches only comments: it writes them into the file that the program names. */
function comments(url) {
  const { id, video } = videoOf(url) ?? fail(`[youtube] ${url}: Video unavailable`);
  if (video.robot) fail(`[youtube] ${id}: ${video.robot}`);
  const list = Array.from({ length: video.comments ?? 0 }, (_, at) => ({
    id: `comment${at}`,
    parent: 'root',
    text: `Made up comment ${at + 1}`,
    author: '@example',
    author_id: 'UCExample9Channel0000000',
    timestamp: 1_796_000_000 + at
  }));
  const [, file = ''] = args.slice(args.indexOf('--print-to-file') + 1);
  const found = { id, extractor: 'youtube', comments: list, comment_count: list.length };
  writeFileSync(file, `${JSON.stringify(found)}\n`);
}

if (!args.includes('--version')) appendFileSync(join(folder, 'runs'), `${args.at(-1)}\n`);
if (args.includes('--version')) print('2026.12.06');
else if (args.includes('-J')) print(JSON.stringify(listing(args.at(-1))));
else if (args.includes('--write-comments')) comments(args.at(-1));
else await download(args.at(-1));
