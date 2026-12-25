<script>
  import { hasText, moment, t } from '../language.svelte.js';
  import { explain, isActive, stateText, waiting } from '../problem.js';
  import { status } from '../state/server.svelte.js';
  import { session } from '../state/session.svelte.js';
  import JobProgress from './JobProgress.svelte';
  import StateLabel from './StateLabel.svelte';

  /** One job in a list; the whole row leads to it. */
  /** @type {{job: import('../api/types.js').Job}} */
  let { job } = $props();
  const time = $derived(job.finished_at ?? job.started_at ?? job.created_at);
  const problem = $derived(explain(job, session.isAdmin, hasText));
  const later = $derived(waiting(job, status.server, Date.now()));
  /** Its turn needs no words, but everything else that keeps a job from starting does. */
  const plan = $derived.by(() => {
    if (later?.time) return t(later.key, { time: moment(later.time) });
    if (later && later.key !== 'web.job.waiting') return t(later.key);
    return ['blocked', 'failed'].includes(job.state) ? t('web.job.never') : null;
  });
</script>

<li>
  <a href="/jobs/{job.id}">
    <span class="title foreign" dir="auto">{job.title ?? job.identifier ?? job.url}</span>
    <span class="facts">
      <StateLabel text={stateText(job)} />
      <time class="muted small numbers" datetime={time}>{moment(time)}</time>
    </span>
    {#if isActive(job)}
      <JobProgress {job} />
    {/if}
    {#if problem}
      <span class="muted small reason">{t(problem.reason)}</span>
    {/if}
    {#if plan}<span class="muted small">{plan}</span>{/if}
  </a>
</li>

<style>
  a {
    display: grid;
    gap: 0.375rem;
    padding: 0.875rem 1rem;
    color: inherit;
    text-decoration: none;
    border-radius: var(--control-radius);
  }

  a:focus-visible {
    outline-offset: -3px;
  }

  a:hover .title {
    text-decoration: underline;
    text-underline-offset: 0.18em;
  }

  .title,
  .reason {
    display: -webkit-box;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    overflow: hidden;
  }

  .title {
    font-weight: 600;
    line-height: 1.35;
  }

  .facts {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0 1rem;
    font-size: 0.9375rem;
  }

  @media (min-width: 700px) {
    a {
      padding-inline: 1.5rem;
    }
  }
</style>
