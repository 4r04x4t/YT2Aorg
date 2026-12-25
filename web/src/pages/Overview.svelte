<script>
  import EmptyState from '../lib/components/EmptyState.svelte';
  import JobRows from '../lib/components/JobRows.svelte';
  import LinkButton from '../lib/components/LinkButton.svelte';
  import LoadError from '../lib/components/LoadError.svelte';
  import NoticeRow from '../lib/components/NoticeRow.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import ServerFacts from '../lib/components/ServerFacts.svelte';
  import Skeleton from '../lib/components/Skeleton.svelte';
  import StateLabel from '../lib/components/StateLabel.svelte';
  import { applyProgress, replace } from '../lib/joblist.js';
  import { n, t } from '../lib/language.svelte.js';
  import { keepFresh } from '../lib/state/resource.svelte.js';
  import { loadOverview, onEvent, status } from '../lib/state/server.svelte.js';
  import { session } from '../lib/state/session.svelte.js';
  import { isActive } from '../lib/problem.js';

  /** @typedef {import('../lib/api/types.js').Overview} Overview */
  /** @typedef {import('../lib/api/types.js').Job} Job */

  const overview = keepFresh((signal) => loadOverview(signal), { topics: ['overview', 'jobs'] });
  const data = $derived(overview.data);
  const server = $derived(status.server);
  const waiting = $derived(data?.counts?.queued ?? 0);
  const nothing = $derived(data !== null && isEmpty(data));

  /** @param {Overview} all */
  function isEmpty({ counts, running, recent }) {
    if (running.length || recent.length) return false;
    return (
      !counts ||
      counts.queued + counts.active + counts.blocked + counts.needs_session + counts.failed + counts.done ===
        0
    );
  }

  /** @param {Job[]} running */
  const setRunning = (running) => data && overview.set({ ...data, running });

  $effect(() =>
    onEvent('job', (/** @type {Job} */ job) => {
      const known = data?.running.some((other) => other.id === job.id);
      if (known && isActive(job)) setRunning(replace(data?.running ?? [], job));
      else if (known || isActive(job)) overview.reload();
    })
  );
  $effect(() => onEvent('progress', (event) => setRunning(applyProgress(data?.running ?? [], event))));
  $effect(() => onEvent('server', () => overview.reload()));
</script>

<PageHead title={t('web.overview.title')}>
  {#if data && server}
    <p class="calm">
      <span class="queue">
        {t('web.overview.queue')}: <StateLabel text="web.overview.queue.{server.queue}" />
      </span>
      {#if !data.notices.length}<span class="muted">{t('web.overview.attention_none')}</span>{/if}
    </p>
  {/if}
</PageHead>

{#if data}
  {#if data.notices.length}
    <section class="stack">
      <h2>{t('web.overview.attention')}</h2>
      <ul class="stack" role="list">
        {#each data.notices as notice (`${notice.code} ${notice.params.site ?? notice.params.reasons ?? ''}`)}
          <li><NoticeRow {notice} solved={overview.reload} /></li>
        {/each}
      </ul>
    </section>
  {/if}

  {#if nothing}
    <EmptyState title={t('web.overview.empty.title')}>
      <p>{t('web.overview.empty.step')}</p>
      {#snippet actions()}
        <LinkButton kind="main" href="/add">{t('web.overview.empty.action')}</LinkButton>
      {/snippet}
    </EmptyState>
  {:else}
    <section class="stack">
      <h2>{t('web.overview.running')}</h2>
      {#if data.running.length}
        <JobRows jobs={data.running} />
      {:else}
        <p class="muted">{t('web.overview.running_none')}</p>
      {/if}
      {#if waiting}<p><a href="/jobs">{n('web.overview.waiting', waiting)}</a></p>{/if}
    </section>
    {#if data.recent.length}
      <section class="stack">
        <h2>{t('web.overview.recent')}</h2>
        <JobRows jobs={data.recent} />
      </section>
    {/if}
  {/if}
  {#if session.isAdmin}<ServerFacts {data} server={server ?? data.server} />{/if}
{:else if overview.error}
  <LoadError error={overview.error} retry={overview.reload} />
{:else}
  <Skeleton rows={4} />
{/if}

<style>
  li {
    inline-size: 100%;
  }

  .calm {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 0.25rem 1.5rem;
  }

  .queue {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
    font-size: var(--lead);
  }
</style>
