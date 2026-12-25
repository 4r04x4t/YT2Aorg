<script>
  import { itemAddress, shortAddress } from '../format.js';
  import { dateTime, t } from '../language.svelte.js';
  import { session } from '../state/session.svelte.js';
  import Facts from './Facts.svelte';
  import OuterLink from './OuterLink.svelte';

  /** @type {{job: import('../api/types.js').Job}} */
  let { job } = $props();
  const item = $derived(itemAddress(job.item_url));
  const owner = $derived(
    job.owner.local
      ? t('web.job.fact.owner_local')
      : t('web.job.fact.owner_user', { id: String(job.owner.id) })
  );
</script>

<section class="stack">
  <h2>{t('web.job.facts')}</h2>
  <Facts>
    <div>
      <dt>{t('web.job.fact.link')}</dt>
      <dd dir="ltr"><OuterLink href={job.url}>{shortAddress(job.url)}</OuterLink></dd>
    </div>
    {#if item}
      <div>
        <dt>{t('web.job.fact.item')}</dt>
        <dd dir="ltr"><OuterLink href={item}>{shortAddress(item)}</OuterLink></dd>
      </div>
    {/if}
    <div>
      <dt>{t('web.job.fact.collection')}</dt>
      <dd>{job.collection ?? t('web.job.fact.collection_default')}</dd>
    </div>
    {#if job.attempts}
      <div>
        <dt>{t('web.job.fact.attempts')}</dt>
        <dd>{t('web.job.fact.attempts_value', { count: job.attempts, max: job.max_attempts })}</dd>
      </div>
    {/if}
    <div>
      <dt>{t('web.job.fact.added')}</dt>
      <dd>{dateTime(job.created_at)}</dd>
    </div>
    {#if job.started_at}
      <div>
        <dt>{t('web.job.fact.started')}</dt>
        <dd>{dateTime(job.started_at)}</dd>
      </div>
    {/if}
    {#if job.finished_at}
      <div>
        <dt>{t('web.job.fact.finished')}</dt>
        <dd>{dateTime(job.finished_at)}</dd>
      </div>
    {/if}
    {#if session.isAdmin}<div>
        <dt>{t('web.job.fact.owner')}</dt>
        <dd>{owner}</dd>
      </div>{/if}
    <div>
      <dt>{t('web.job.fact.id')}</dt>
      <dd class="mono" dir="ltr">{job.id}</dd>
    </div>
  </Facts>
</section>
