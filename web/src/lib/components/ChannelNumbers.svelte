<script>
  import { day, moment, n, t } from '../language.svelte.js';

  /** What was found in a channel, as far as it is not zero, and when the server looks again. */
  /** @type {{channel: import('../api/types.js').Channel}} */
  let { channel } = $props();
  const names = /** @type {const} */ (['waiting', 'streams', 'members', 'unavailable', 'over_limit']);
  const found = $derived(names.filter((name) => channel.videos[name] > 0));
</script>

{#if found.length}
  <span class="numbers list">
    {#each found as name (name)}<span>{n(`web.channels.${name}`, channel.videos[name])}</span>{/each}
  </span>
{/if}
{#if channel.trouble}
  <span class="trouble">
    {t(`web.channels.trouble.${channel.trouble.code}`, {
      count: channel.trouble.failures,
      since: moment(channel.trouble.since)
    })}
  </span>
{/if}
{#if channel.deletion}
  <span class="small">
    {t(
      channel.deletion.earliest === channel.deletion.latest
        ? 'web.channels.deletion_on'
        : 'web.channels.deletion_between',
      { earliest: day(channel.deletion.earliest), latest: day(channel.deletion.latest) }
    )}
  </span>
{/if}
<span class="muted small numbers list">
  <span>
    {channel.last_checked_at
      ? t('web.channels.last_check', { time: moment(channel.last_checked_at) })
      : t('web.channels.never_checked')}
  </span>
  {#if channel.next_check_at && !channel.paused}
    <span>{t('web.channels.next_check', { time: moment(channel.next_check_at) })}</span>
  {/if}
</span>

<style>
  .list {
    display: flex;
    flex-wrap: wrap;
    gap: 0 1.25rem;
  }

  .trouble {
    color: var(--danger);
    font-weight: 600;
  }

  .numbers:not(.small) {
    font-size: 0.9375rem;
  }
</style>
