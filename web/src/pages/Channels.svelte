<script>
  import ChannelRow from '../lib/components/ChannelRow.svelte';
  import Button from '../lib/components/Button.svelte';
  import EmptyState from '../lib/components/EmptyState.svelte';
  import LinkButton from '../lib/components/LinkButton.svelte';
  import LoadError from '../lib/components/LoadError.svelte';
  import Notice from '../lib/components/Notice.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import Skeleton from '../lib/components/Skeleton.svelte';
  import { announce } from '../lib/announce.svelte.js';
  import { t } from '../lib/language.svelte.js';
  import { address } from '../lib/router.js';
  import { takeMessage } from '../lib/state/channels.svelte.js';
  import { keepFresh } from '../lib/state/resource.svelte.js';
  import { api } from '../lib/state/session.svelte.js';

  /** @typedef {import('../lib/api/types.js').Channel} Channel */

  const step = 50;
  let count = $state(step);
  let growing = $state(false);
  const message = takeMessage();
  if (message) announce(message);

  /** @param {AbortSignal} signal */
  async function load(signal) {
    /** @type {Channel[]} */
    const channels = [];
    for (;;) {
      const query = { limit: String(step), offset: String(channels.length) };
      const answer = await api.get(address('/channels', query), { signal });
      channels.push(...answer.channels);
      if (!answer.has_more || channels.length >= count) return { channels, more: answer.has_more };
    }
  }

  const list = keepFresh(load, { topics: ['channels'] });

  async function showMore() {
    growing = true;
    count += step;
    await list.reload();
    growing = false;
  }
</script>

<PageHead title={t('web.channels.title')}><p class="prose">{t('web.channels.intro')}</p></PageHead>

{#if message}<Notice severity="good"><p>{message}</p></Notice>{/if}

{#if list.data}
  {#if list.data.channels.length}
    <div><LinkButton kind="main" icon="add" href="/channels/new">{t('web.channels.add')}</LinkButton></div>
    <ul class="panel lines" role="list">
      {#each list.data.channels as channel (channel.id)}<ChannelRow {channel} />{/each}
    </ul>
    {#if list.data.more}
      <div>
        <Button busy={growing} busyText={t('web.common.loading')} onclick={showMore}>
          {t('web.common.show_more')}
        </Button>
      </div>
    {/if}
  {:else}
    <EmptyState title={t('web.channels.empty.title')}>
      <p>{t('web.channels.empty.step')}</p>
      {#snippet actions()}
        <LinkButton kind="main" icon="add" href="/channels/new">{t('web.channels.add')}</LinkButton>
      {/snippet}
    </EmptyState>
  {/if}
{:else if list.error}
  <LoadError error={list.error} retry={list.reload} />
{:else}
  <Skeleton rows={3} />
{/if}
