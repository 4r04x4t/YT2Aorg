<script>
  import { hasText, length, moment, n, size, t } from '../language.svelte.js';
  import Button from './Button.svelte';
  import { itemAddress } from '../format.js';
  import Icon from './Icon.svelte';
  import OuterLink from './OuterLink.svelte';

  /** A list of 200 videos would push the decision out of sight. */
  const few = 8;

  /** @type {{videos: import('../api/types.js').PreviewVideo[], more: number}} */
  let { videos, more } = $props();

  let all = $state(false);
  const shown = $derived(all || videos.length <= few + 2 ? videos : videos.slice(0, few));
  const hidden = $derived(videos.length - shown.length);

  /** @param {{code: string, params: Record<string, string | number>}} note */
  function noteText({ code, params }) {
    const name = code === 'from_now' && params.time ? 'from_now_since' : code;
    const key = `web.add.note.${name}`;
    if (!hasText(key)) return null;
    return t(key, params.time ? { time: moment(String(params.time)) } : {});
  }
</script>

<ul class="panel lines" role="list">
  {#each shown as video (video.url)}
    {@const item = itemAddress(video.item_url)}
    <li>
      <p class="title foreign" dir="auto">{video.title ?? video.url}</p>
      <p class="facts muted small numbers">
        <span class="foreign">{video.site}</span>
        {#if video.duration_seconds !== null}<span>{length(video.duration_seconds)}</span>{/if}
        {#if video.size_bytes !== null}<span>
            {t('web.add.preview.size', { size: size(video.size_bytes) })}
          </span>{/if}
        {#if !video.checked && !item}<span>{t('web.add.preview.unchecked')}</span>{/if}
      </p>
      {#if item}
        <p class="note small">
          <Icon name="good" />
          <span>
            {t('web.add.note.archived')}
            <OuterLink href={item}>{t('web.job.open_item')}</OuterLink>
          </span>
        </p>
      {/if}
      {#if video.job_id}
        <p class="note small">
          <Icon name="info" />
          <span>
            {t('web.add.note.part_archived')}
            <a href="/jobs/{video.job_id}">{t('web.add.note.part_archived_open')}</a>
          </span>
        </p>
      {/if}
      {#each video.notes.map(noteText) as note (note)}
        {#if note}<p class="note small"><Icon name="info" /><span>{note}</span></p>{/if}
      {/each}
    </li>
  {/each}
</ul>
{#if hidden + more}
  <div class="row">
    <p class="muted">{n('web.common.and_more', hidden + more)}</p>
    {#if hidden}<Button kind="quiet" onclick={() => (all = true)}>{t('web.common.show_more')}</Button>{/if}
  </div>
{/if}

<style>
  li {
    display: grid;
    gap: 0.25rem;
    padding: 0.875rem 1rem;
  }

  .title {
    font-weight: 600;
  }

  .facts {
    display: flex;
    flex-wrap: wrap;
    gap: 0 1rem;
  }

  .note {
    display: flex;
    gap: 0.5rem;
    margin-block-start: 0.25rem;
  }

  .note > :global(svg) {
    inline-size: 1.25rem;
    block-size: 1.25rem;
    color: var(--muted);
  }

  @media (min-width: 700px) {
    li {
      padding-inline: 1.5rem;
    }
  }
</style>
