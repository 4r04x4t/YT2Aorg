<script>
  import { afterColon, t } from '../language.svelte.js';
  import { here } from '../location.svelte.js';
  import { status } from '../state/server.svelte.js';
  import { session } from '../state/session.svelte.js';
  import LinkButton from './LinkButton.svelte';
  import Notice from './Notice.svelte';

  const server = $derived(status.server);
  const page = $derived(here.route.name);
  /** Overview and job say it themselves, and the page that solves the problem needs no pointer to itself. */
  const quiet = $derived(
    (page === 'overview' && session.isAdmin) ||
      (server?.queue === 'paused' && ['setup', 'keys'].includes(page)) ||
      (server?.queue === 'held' && page === 'job') ||
      (server?.hold === 'archive_keys' && page === 'keys')
  );
  const advice = $derived(
    !session.isAdmin
      ? 'web.banner.on_hold.user'
      : server?.hold === 'archive_spam'
        ? 'web.problem.archive_spam.step'
        : `web.notice.${server?.hold}.step`
  );
</script>

{#if server?.queue === 'paused' && !quiet}
  {#if session.isAdmin}
    <Notice severity="warning" title={t('web.banner.paused')}>
      {#snippet actions()}<LinkButton href="/setup">{t('web.banner.setup')}</LinkButton>{/snippet}
    </Notice>
  {:else}
    <Notice severity="warning"><p>{t('web.banner.paused_user')}</p></Notice>
  {/if}
{:else if server?.queue === 'held' && server.hold && !quiet}
  <Notice
    severity="error"
    title={t('web.banner.held', { reason: afterColon(t(`web.problem.${server.hold}.reason`)) })}
  >
    <p>{t(advice)}</p>
    {#if session.isAdmin && server.hold === 'archive_keys'}
      <p><a href="/settings/archive-keys">{t('web.notice.archive_keys.action')}</a></p>
    {/if}
  </Notice>
{/if}
