<script>
  import { onDestroy } from 'svelte';
  import LoadError from '../lib/components/LoadError.svelte';
  import Button from '../lib/components/Button.svelte';
  import KeysForm from '../lib/components/KeysForm.svelte';
  import LinkButton from '../lib/components/LinkButton.svelte';
  import Notice from '../lib/components/Notice.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import Skeleton from '../lib/components/Skeleton.svelte';
  import { t } from '../lib/language.svelte.js';
  import { keepFresh } from '../lib/state/resource.svelte.js';
  import { loadOverview, onEvent, status } from '../lib/state/server.svelte.js';
  import { api } from '../lib/state/session.svelte.js';

  /** @typedef {import('../lib/api/types.js').KeysState} KeysState */

  /** @type {ReturnType<typeof keepFresh<KeysState>>} */
  const keys = keepFresh((signal) => api.get('/settings/archive-keys', { signal }));
  let replacing = $state(false);
  /** @type {KeysState | null} */
  let saved = $state.raw(null);
  const now = $derived(keys.data?.state);
  const open = $derived(!saved && (replacing || now === 'missing' || now === 'rejected'));
  const tones = /** @type {const} */ ({
    accepted: 'good',
    unknown: 'info',
    rejected: 'error',
    missing: 'warning'
  });

  onDestroy(onEvent('server', () => keys.reload()));

  /** @param {KeysState} answer */
  function done(answer) {
    saved = answer;
    replacing = false;
    keys.set(answer);
    loadOverview().catch(() => {});
  }
</script>

<PageHead title={t('web.keys.title')}><p class="prose">{t('web.keys.intro')}</p></PageHead>

{#if keys.data && now}
  {#if keys.data.source === 'environment'}
    <Notice severity="info"><p>{t('web.keys.environment')}</p></Notice>
  {:else}
    {#if saved}
      <Notice severity={saved.state === 'accepted' ? 'good' : 'info'} focus>
        <p>{t(saved.state === 'accepted' ? 'web.keys.saved.accepted' : 'web.keys.saved.unknown')}</p>
        {#snippet actions()}
          {#if status.ready}
            <LinkButton kind="main" href="/add">{t('web.setup.done.action')}</LinkButton>
          {:else}
            <LinkButton kind="main" href="/setup">{t('web.banner.setup')}</LinkButton>
          {/if}
        {/snippet}
      </Notice>
    {:else}
      <Notice severity={tones[now]}><p>{t(`web.keys.state.${now}`)}</p></Notice>
    {/if}
    {#if open}
      <KeysForm path={keys.data.path} {done} environment={keys.reload} />
    {:else}
      <div><Button onclick={() => ((replacing = true), (saved = null))}>{t('web.keys.replace')}</Button></div>
    {/if}
  {/if}
{:else if keys.error}
  <LoadError error={keys.error} retry={keys.reload} />
{:else}
  <Skeleton />
{/if}
