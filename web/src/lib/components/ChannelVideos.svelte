<script>
  import { webAddress } from '../format.js';
  import { hasText, moment, t } from '../language.svelte.js';
  import { address } from '../router.js';
  import { keepFresh } from '../state/resource.svelte.js';
  import { api } from '../state/session.svelte.js';
  import Button from './Button.svelte';
  import LoadError from './LoadError.svelte';
  import OuterLink from './OuterLink.svelte';
  import Skeleton from './Skeleton.svelte';

  /** @typedef {import('../api/types.js').ChannelVideo} ChannelVideo */

  /** What the server found in a channel, and what it made of it. */
  /** @type {{path: string, checked: boolean}} checked: the server has looked at least once */
  let { path, checked } = $props();
  const step = 20;
  let count = $state(step);
  let growing = $state(false);
  /** @type {ReturnType<typeof keepFresh<{videos: ChannelVideo[], has_more: boolean}>>} */
  const list = keepFresh(
    (signal) => api.get(address(`${path}/videos`, { limit: String(Math.min(count, 100)) }), { signal }),
    { topics: ['channels'] }
  );

  /** @param {string} state */
  function stateOf(state) {
    const key = `web.video.${state}`;
    return hasText(key) && state !== 'other' ? t(key) : t('web.video.other', { state });
  }

  async function showMore() {
    growing = true;
    count += 40;
    await list.reload();
    growing = false;
  }
</script>

<section class="stack">
  <h2>{t('web.channel.videos')}</h2>
  {#if list.data}
    {#if list.data.videos.length}
      <ul class="panel lines" role="list">
        {#each list.data.videos as video (video.id)}
          <li>
            <p class="title foreign" dir="auto">
              {#if webAddress(video.url)}
                <OuterLink href={video.url}>{video.title ?? video.id}</OuterLink>
              {:else}{video.title ?? video.id}{/if}
            </p>
            <p class="facts">
              <span>{stateOf(video.state)}</span>
              <time class="muted small numbers" datetime={video.published_at ?? video.updated_at}>
                {moment(video.published_at ?? video.updated_at)}
              </time>
            </p>
          </li>
        {/each}
      </ul>
      {#if list.data.has_more && count < 100}
        <Button busy={growing} busyText={t('web.common.loading')} onclick={showMore}>
          {t('web.common.show_more')}
        </Button>
      {/if}
    {:else}
      <p class="muted">{t(checked ? 'web.channel.videos_none' : 'web.channel.videos_empty')}</p>
    {/if}
  {:else if list.error}
    <LoadError error={list.error} retry={list.reload} />
  {:else}
    <Skeleton rows={3} />
  {/if}
</section>

<style>
  li {
    display: grid;
    gap: 0.125rem;
    padding: 0.75rem 1rem;
  }

  .title {
    font-weight: 600;
  }

  .facts {
    display: flex;
    flex-wrap: wrap;
    justify-content: space-between;
    gap: 0 1rem;
    font-size: 0.9375rem;
  }

  @media (min-width: 700px) {
    li {
      padding-inline: 1.5rem;
    }
  }
</style>
