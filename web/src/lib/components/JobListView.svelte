<script>
  import { n, t } from '../language.svelte.js';
  import { jobList } from '../state/jobs.svelte.js';
  import { session } from '../state/session.svelte.js';
  import Button from './Button.svelte';
  import EmptyState from './EmptyState.svelte';
  import JobRows from './JobRows.svelte';
  import LinkButton from './LinkButton.svelte';
  import LoadError from './LoadError.svelte';
  import Skeleton from './Skeleton.svelte';

  /** @type {{filter: {view: string, state: string, q: string}, clear: () => void}} */
  let { filter, clear } = $props();
  // The component is made anew for every filter.
  // svelte-ignore state_referenced_locally
  const list = jobList(filter);
  const days = $derived(session.data?.retention_days ?? 0);
</script>

{#if list.jobs}
  {#if list.waiting}
    <div><Button onclick={list.showNew}>{n('web.jobs.new', list.waiting)}</Button></div>
  {/if}
  {#if list.jobs.length}
    <JobRows jobs={list.jobs} />
  {:else if filter.q}
    <EmptyState title={t('web.jobs.empty.search')}>
      {#snippet actions()}<Button onclick={clear}>{t('web.jobs.search.clear')}</Button>{/snippet}
    </EmptyState>
  {:else}
    <EmptyState title={t(`web.jobs.empty.${filter.view}`)}>
      {#snippet actions()}
        {#if filter.view === 'queue'}
          <LinkButton kind="main" href="/add">{t('web.overview.empty.action')}</LinkButton>
        {/if}
      {/snippet}
    </EmptyState>
  {/if}
  {#if list.more}
    <div>
      <Button busy={list.growing} busyText={t('web.common.loading')} onclick={list.showMore}>
        {t('web.common.show_more')}
      </Button>
    </div>
  {/if}
  {#if filter.view === 'history' && days}
    <p class="muted small prose">{t('web.jobs.retention', { days })}</p>
  {/if}
{:else if list.error}
  <LoadError error={list.error} retry={list.reload} />
{:else}
  <Skeleton rows={5} />
{/if}
