// Lets time pass: links are looked up, videos are downloaded and uploaded, parts of the setup appear.
import { iso, isActive, makeProgress } from './data.js';
import { finishRequest } from './channels.js';
import { advancePreview } from './previews.js';

const size = 240e6;
const downloadSpeed = 24e6;
const uploadSpeed = 16e6;

/** @param {import('./api.js').FakeApi} api */
export function tick(api) {
  if (api.frozen) return;
  for (const preview of api.previews.values()) advancePreview(api, preview);
  for (const request of api.requests.values()) {
    request.age += 1;
    if (request.view.state === 'checking' && request.age >= 2) finishRequest(api, request);
  }
  for (const step of api.plan?.splice(0, 1) ?? []) if (step) api.install(step);
  if (!api.ready() || api.hold) return;
  startNext(api, 'video');
  startNext(api, 'live');
  for (const job of api.jobs.filter(isActive)) advanceJob(api, job);
}

function startNext(api, kind) {
  if (api.jobs.some((job) => job.kind === kind && isActive(job))) return;
  const due = (job) => !job.next_run_at || Date.parse(job.next_run_at) <= api.now();
  const next = api.jobs.findLast((job) => job.kind === kind && job.state === 'queued' && due(job));
  if (!next) return;
  const name = new URL(next.url).searchParams.get('v') ?? 'video';
  Object.assign(next, {
    state: 'leased',
    attempts: next.attempts + 1,
    problem: null,
    next_run_at: null,
    identifier: `youtube-${name}`,
    started_at: iso(api.now())
  });
  api.changed(next);
  api.serverChanged();
}

function moveOn(api, job, state) {
  Object.assign(job, { state, progress: null });
  api.changed(job);
}

/** @type {Record<string, (api: any, job: any) => void>} */
const steps = {
  leased: (api, job) => moveOn(api, job, 'downloading'),
  downloading(api, job) {
    if (job.kind === 'live') return record(api, job);
    return transfer(api, job, 'download', downloadSpeed, 'uploading');
  },
  uploading: (api, job) => transfer(api, job, 'upload', uploadSpeed, 'verifying'),
  verifying(api, job) {
    job.item_url = `https://archive.org/details/${job.identifier}`;
    job.finished_at = iso(api.now());
    moveOn(api, job, 'done');
    api.serverChanged();
    api.emit('refresh', { topics: ['overview'] });
  }
};

function advanceJob(api, job) {
  steps[job.state]?.(api, job);
}

function record(api, job) {
  job.live ??= { parts_uploaded: 0, from_start: true, first_captured_at: iso(api.now()) };
}

function transfer(api, job, step, speed, next) {
  const total = job.progress?.step === step ? job.progress.total_bytes : (job.size ?? size);
  const done = (job.progress?.step === step ? job.progress.done_bytes : 0) + speed;
  if (done >= total) return moveOn(api, job, next);
  const file = `${job.identifier.replace('youtube-', '')}${step === 'download' ? '.f137.mp4' : '.mp4'}`;
  job.progress = makeProgress(api.now(), step, file, done, total, speed);
  return api.emit('progress', { job_id: job.id, progress: job.progress });
}
