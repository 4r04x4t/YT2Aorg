<script>
  import { untrack } from 'svelte';
  import { announce } from '../lib/announce.svelte.js';
  import { asApiError, errorText } from '../lib/api/errors.js';
  import Button from '../lib/components/Button.svelte';
  import LinkButton from '../lib/components/LinkButton.svelte';
  import LoadError from '../lib/components/LoadError.svelte';
  import Notice from '../lib/components/Notice.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import SetupCard from '../lib/components/SetupCard.svelte';
  import Skeleton from '../lib/components/Skeleton.svelte';
  import { hasText, t } from '../lib/language.svelte.js';
  import { arrange, countRequired, lowSpace } from '../lib/setup.js';
  import { keepFresh } from '../lib/state/resource.svelte.js';
  import { loadOverview, onEvent, status } from '../lib/state/server.svelte.js';
  import { api } from '../lib/state/session.svelte.js';

  /** @typedef {import('../lib/api/types.js').Setup} Setup */
  /** @typedef {import('../lib/api/types.js').SetupItem} SetupItem */

  /** @type {ReturnType<typeof keepFresh<Setup>>} */
  const setup = keepFresh((signal) => api.get('/setup', { signal }), { every: 15_000 });
  /** Cards keep their places while parts become ready. */
  /** @type {string[][]} */
  let places = $state.raw([]);
  /** @type {Set<string>} */
  let readyBefore = new Set();
  /** Who only looks at a server that works is not asked to finish anything. */
  let title = $state(status.server?.ready ? 'web.settings.setup.title' : 'web.setup.title');
  let checking = $state(false);
  let failure = $state('');

  const items = $derived(setup.data?.items ?? []);
  const required = $derived(countRequired(items));
  /** The queue started once and keeps running, although something has gone since. */
  const lost = $derived(status.server?.ready ?? false);
  const canAdd = $derived(items.some((item) => item.id === 'ytdlp' && item.state === 'ready'));

  $effect(() => {
    const { data } = setup;
    if (!data) return;
    untrack(() => {
      if (!places.length && data.ready) title = 'web.settings.setup.title';
      places = arrange(data.items, places);
      tellNews(data);
    });
  });
  $effect(() => onEvent('server', () => setup.reload()));

  /** @param {Setup} now */
  function tellNews(now) {
    const ready = now.items.filter((item) => item.state === 'ready').map((item) => item.id);
    const news = readyBefore.size ? ready.filter((id) => !readyBefore.has(id)) : [];
    if (now.ready && news.length) announce(t('web.setup.done.title'));
    else if (news.length) {
      announce(news.map((id) => `${t(`web.setup.${id}.title`)}: ${t('web.setup.state.ready')}`).join('. '));
    }
    readyBefore = new Set([...ready, '']);
  }

  async function checkNow() {
    checking = true;
    failure = '';
    try {
      setup.set(await api.write('POST', '/setup/check', undefined, { limit: 45_000 }));
      loadOverview().catch(() => {});
    } catch (cause) {
      const { code, params } = asApiError(cause);
      failure = t(errorText(code, hasText), params);
    }
    checking = false;
  }

  /** @param {string[]} ids @returns {SetupItem[]} */
  const itemsOf = (ids) => ids.flatMap((id) => items.find((item) => item.id === id) ?? []);
</script>

<PageHead title={t(title)}>
  {#if setup.data && !setup.data.ready}
    <p class="prose">
      {t(lost ? 'web.setup.lost' : 'web.setup.intro')}
      {#if !canAdd}{t('web.setup.cannot_add')}{:else if !lost}{t('web.setup.can_add')}{/if}
    </p>
  {/if}
</PageHead>

{#if setup.data}
  {#if setup.data.ready && items.some(lowSpace)}
    <Notice severity="error" title={t('web.notice.disk_full.title')}>
      <p>{t('web.notice.disk_full.step')}</p>
    </Notice>
  {:else if setup.data.ready}
    <Notice severity="good" title={t('web.setup.done.title')}>
      <p>{t('web.setup.done.step')}</p>
      {#snippet actions()}
        <LinkButton kind="main" href="/add">{t('web.setup.done.action')}</LinkButton>
      {/snippet}
    </Notice>
  {/if}
  {#if !setup.data.ready}
    <p class="count">{t('web.setup.progress', { done: required.ready, total: required.total })}</p>
  {/if}
  <ul class="stack" role="list">
    {#each places as ids (ids.join())}
      <li><SetupCard items={itemsOf(ids)} /></li>
    {/each}
  </ul>
  <div class="stack">
    <Button write busy={checking} busyText={t('web.setup.checking')} onclick={checkNow}>
      {t('web.setup.check_now')}
    </Button>
    {#if failure}<Notice severity="error" focus><p>{failure}</p></Notice>{/if}
    {#if !setup.data.ready}<p class="muted small">{t('web.setup.auto')}</p>{/if}
  </div>
{:else if setup.error}
  <LoadError error={setup.error} retry={setup.reload} />
{:else}
  <Skeleton rows={4} />
{/if}

<style>
  .count {
    font-weight: 600;
  }

  li {
    inline-size: 100%;
  }
</style>
