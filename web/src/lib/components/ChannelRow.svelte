<script>
  import { shortAddress } from '../format.js';
  import ChannelNumbers from './ChannelNumbers.svelte';
  import StateLabel from './StateLabel.svelte';

  /** @type {{channel: import('../api/types.js').Channel}} */
  let { channel } = $props();
</script>

<li>
  <a href="/channels/{encodeURIComponent(channel.id)}">
    {#if channel.name}
      <span class="title foreign" dir="auto">{channel.name}</span>
      <span class="muted small foreign" dir="ltr">{shortAddress(channel.url)}</span>
    {:else}
      <span class="title foreign" dir="ltr">{shortAddress(channel.url)}</span>
    {/if}
    <span class="facts">
      <StateLabel text="web.channels.state.{channel.state}" />
      <span class="muted small foreign" dir="ltr">{channel.collection}</span>
    </span>
    <ChannelNumbers {channel} />
  </a>
</li>

<style>
  a {
    display: grid;
    gap: 0.375rem;
    padding: 0.875rem 1rem;
    color: inherit;
    text-decoration: none;
    border-radius: var(--control-radius);
  }

  a:focus-visible {
    outline-offset: -3px;
  }

  a:hover .title {
    text-decoration: underline;
    text-underline-offset: 0.18em;
  }

  .title {
    font-weight: 600;
  }

  .facts {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0 1rem;
    font-size: 0.9375rem;
  }

  @media (min-width: 700px) {
    a {
      padding-inline: 1.5rem;
    }
  }
</style>
