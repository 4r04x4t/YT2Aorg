<script>
  import { dateTime, size, t } from '../language.svelte.js';
  import ProgressBar from './ProgressBar.svelte';

  /** How busy the server is and what it has left. Users do not see this. */
  /** @type {{data: import('../api/types.js').Overview, server: import('../api/types.js').ServerState}} */
  let { data, server } = $props();
  const cap = $derived(data.data_cap);
</script>

{#snippet workers(/** @type {import('../api/types.js').Workers} */ value)}
  {t('web.overview.workers_value', { busy: value.busy, total: value.total })}
{/snippet}

<section class="stack">
  <h2>{t('web.overview.server')}</h2>
  <dl class="panel padded">
    <div>
      <dt>{t('web.overview.workers')}</dt>
      <dd>{@render workers(server.workers.video)}</dd>
    </div>
    <div>
      <dt>{t('web.overview.workers_live')}</dt>
      <dd>{@render workers(server.workers.live)}</dd>
    </div>
    {#if data.disk}
      <div>
        <dt>{t('web.overview.disk')}</dt>
        <dd>
          {size(data.disk.free_bytes)}
          <span class="muted small">
            {t('web.overview.disk_reserve', { reserve: size(data.disk.reserve_bytes) })}
          </span>
        </dd>
      </div>
    {/if}
    <div class={{ wide: cap !== null }}>
      <dt>{t('web.overview.cap')}</dt>
      {#if cap}
        <dd>
          {t(cap.period === 'day' ? 'web.overview.cap_day' : 'web.overview.cap_month', {
            used: size(cap.used_bytes),
            limit: size(cap.limit_bytes)
          })}
          <ProgressBar label={t('web.overview.cap')} value={cap.used_bytes} max={cap.limit_bytes} />
          <span class="muted small">{t('web.overview.cap_reset', { time: dateTime(cap.resets_at) })}</span>
        </dd>
      {:else}
        <dd>{t('web.overview.cap_none')}</dd>
      {/if}
    </div>
    <div>
      <dt>{t('web.overview.telegram')}</dt>
      <dd>{t(server.telegram ? 'web.common.on' : 'web.common.off')}</dd>
    </div>
    <div>
      <dt>{t('web.overview.version')}</dt>
      <dd>{server.version}</dd>
    </div>
  </dl>
</section>

<style>
  dl {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(9rem, 100%), 1fr));
    gap: 1.25rem 1.5rem;
    font-variant-numeric: tabular-nums;
  }

  .wide {
    grid-column: 1 / -1;
  }

  @media (min-width: 700px) {
    dl {
      grid-template-columns: repeat(3, minmax(0, 1fr));
    }

    .wide {
      grid-column: auto;
    }
  }

  dt {
    color: var(--muted);
    font-size: var(--small);
  }

  dd {
    display: grid;
    gap: 0.25rem;
    justify-items: start;
  }
</style>
