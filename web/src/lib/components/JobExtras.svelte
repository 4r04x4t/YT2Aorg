<script>
  import { extrasRows } from '../jobextras.js';
  import { hasText, n, t } from '../language.svelte.js';
  import Facts from './Facts.svelte';

  /** What is archived next to the video of a job. */
  /** @type {{job: import('../api/types.js').Job}} */
  let { job } = $props();
  const rows = $derived(extrasRows(job));

  /** @param {import('../jobextras.js').Line} line */
  function text({ key, params = {}, reason }) {
    if (reason) return t(key, { reason: t(hasText(reason) ? reason : 'web.job.extras.reason.failed') });
    return hasText(`${key}.other`) ? n(key, Number(params.count)) : t(key, params);
  }
</script>

{#if rows.length}
  <section class="stack">
    <h2>{t('web.job.extras.title')}</h2>
    <Facts>
      {#each rows as { label, lines } (label)}
        <div>
          <dt>{t(label)}</dt>
          <dd>
            {#each lines as line (line.key)}<span class="numbers">{text(line)}</span>{/each}
          </dd>
        </div>
      {/each}
    </Facts>
  </section>
{/if}

<style>
  span {
    display: block;
  }
</style>
