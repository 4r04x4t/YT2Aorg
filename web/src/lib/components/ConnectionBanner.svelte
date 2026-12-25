<script>
  import { t } from '../language.svelte.js';
  import { status } from '../state/server.svelte.js';
  import Button from './Button.svelte';
  import Notice from './Notice.svelte';
</script>

{#if status.offline}
  <Notice severity="error" title={t('web.conn.offline.title')}>
    <p>{t('web.conn.offline.step')}</p>
  </Notice>
{:else if status.updated}
  <Notice severity="info" title={t('web.conn.updated')}>
    {#snippet actions()}
      <Button onclick={() => window.location.reload()}>{t('web.conn.reload')}</Button>
    {/snippet}
  </Notice>
{/if}
