<script>
  import { t } from '../language.svelte.js';
  import { status } from '../state/server.svelte.js';
  import { session } from '../state/session.svelte.js';
  import LinkButton from './LinkButton.svelte';
  import Notice from './Notice.svelte';

  /** Says before anything is typed that links cannot be looked up yet. */
</script>

{#if status.server && !status.server.look_up}
  <Notice severity="warning">
    <p>{t('web.refused.not_ready')}</p>
    {#snippet actions()}
      {#if session.isAdmin}
        <LinkButton href="/setup">{t('web.notice.part_missing.action')}</LinkButton>
      {/if}
    {/snippet}
  </Notice>
{/if}
