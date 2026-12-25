<script>
  import { dateTime, n, t } from '../language.svelte.js';
  import { startAgain } from '../state/add.svelte.js';
  import { status } from '../state/server.svelte.js';
  import { session } from '../state/session.svelte.js';
  import Button from './Button.svelte';
  import JobRows from './JobRows.svelte';
  import LinkButton from './LinkButton.svelte';
  import Notice from './Notice.svelte';

  /** @type {{result: import('../api/types.js').ArchiveResult}} */
  let { result } = $props();
  const queued = $derived(result.queued.length);
  const existing = $derived(result.existing.length);
  const limit = $derived(session.data?.limits.queued_jobs ?? 0);
</script>

<div class="stack" tabindex="-1" data-focus-target>
  {#if queued}
    <Notice severity="good" title={n('web.add.result.queued', queued)}>
      {#if !status.ready}<p>{t('web.add.result.paused')}</p>{/if}
    </Notice>
    <JobRows jobs={result.queued} />
  {/if}
  {#if result.awaited}<p>{n('web.add.result.awaited', result.awaited)}</p>{/if}
  {#each result.pauses as { site, until } (site)}
    <Notice severity="warning">
      <p>{t('web.add.result.site_paused', { site, time: dateTime(until) })}</p>
    </Notice>
  {/each}
  {#if result.archived}<p>{n('web.add.result.archived', result.archived)}</p>{/if}
  {#if result.no_room}
    <Notice severity="warning"><p>{n('web.add.result.no_room', result.no_room, { limit })}</p></Notice>
  {/if}
  {#if result.not_recorded}
    <Notice severity="warning"><p>{t('web.add.result.not_recorded')}</p></Notice>
  {/if}
  {#if existing}
    <p>{n('web.add.result.existing', existing)}</p>
    <JobRows jobs={result.existing} />
  {/if}
  {#if result.existing_other}
    <p>{n('web.add.result.existing_other', result.existing_other)}</p>
  {/if}
</div>
<div class="row">
  <LinkButton kind="main" href="/jobs">{t('web.add.result.open')}</LinkButton>
  <Button onclick={startAgain}>{t('web.add.result.again')}</Button>
</div>
