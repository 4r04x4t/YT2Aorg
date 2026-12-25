<script>
  import { untrack } from 'svelte';
  import { announce } from '../lib/announce.svelte.js';
  import JobActions from '../lib/components/JobActions.svelte';
  import JobExtras from '../lib/components/JobExtras.svelte';
  import JobFacts from '../lib/components/JobFacts.svelte';
  import JobStatus from '../lib/components/JobStatus.svelte';
  import LinkButton from '../lib/components/LinkButton.svelte';
  import LoadError from '../lib/components/LoadError.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import Skeleton from '../lib/components/Skeleton.svelte';
  import StateLabel from '../lib/components/StateLabel.svelte';
  import StepList from '../lib/components/StepList.svelte';
  import { t } from '../lib/language.svelte.js';
  import { address } from '../lib/router.js';
  import { needsUser, stateText } from '../lib/problem.js';
  import { oneJob } from '../lib/state/jobs.svelte.js';
  import { session } from '../lib/state/session.svelte.js';

  /** @type {{id: string}} */
  let { id } = $props();
  // The page is made anew for every address.
  // svelte-ignore state_referenced_locally
  const resource = oneJob(id);
  const job = $derived(/** @type {import('../lib/api/types.js').Job | null} */ (resource.data));
  const gone = $derived(resource.error?.code === 'not_found');
  const name = $derived(job ? (job.title ?? job.identifier ?? job.url) : null);
  const at = $derived(job?.state);
  let before = '';

  /** Which list the user probably came from. */
  const list = $derived.by(() => {
    if (job && needsUser(job)) return 'attention';
    return at && ['done', 'skipped', 'cancelled'].includes(at) ? 'history' : 'queue';
  });

  $effect(() => {
    if (!job) return;
    const text = stateText(job);
    untrack(() => {
      if (before && before !== text) announce(t(text));
      before = text;
    });
  });
</script>

<p class="back"><a href={address('/jobs', { view: list })}>{t('web.jobs.title')}</a></p>

{#if gone}
  <PageHead title={t('web.job.missing.title')}>
    <p class="prose">{t('web.job.missing.step')}</p>
  </PageHead>
  <div class="row"><LinkButton href="/jobs?view=history">{t('web.jobs.tab.history')}</LinkButton></div>
{:else}
  <PageHead title={name ?? t('web.job.title')} foreign={name !== null}>
    {#if job}<p class="state"><StateLabel text={stateText(job)} /></p>{/if}
  </PageHead>
  {#if job}
    <div class="stack">
      <StepList {job} />
      <JobStatus {job} />
      <JobActions {job} changed={resource.set} />
    </div>
    <JobExtras {job} />
    <JobFacts {job} />
    {#if session.isAdmin && job.problem?.detail}
      <details class="panel">
        <summary>{t('web.common.technical')}</summary>
        <p class="mono foreign" dir="auto">{job.problem.detail}</p>
      </details>
    {/if}
  {:else if resource.error}
    <LoadError error={resource.error} retry={resource.reload} />
  {:else}
    <Skeleton rows={3} />
  {/if}
{/if}

<style>
  .back {
    margin-block-end: -0.75rem;
  }

  .back a {
    display: inline-flex;
    align-items: center;
    min-block-size: var(--target);
  }

  .state {
    font-size: var(--lead);
  }

  details {
    padding-inline: 1rem;
  }

  details p {
    padding-block-end: 1rem;
  }

  @media (min-width: 700px) {
    details {
      padding-inline: 1.5rem;
    }
  }
</style>
