<script>
  import { t } from '../language.svelte.js';
  import { webAddress } from '../format.js';
  import Icon from './Icon.svelte';

  /**
   * A link to another website. An address that is no web page stays text.
   * @type {{href: string | null | undefined, button?: boolean, children: import('svelte').Snippet}}
   */
  let { href, button = false, children } = $props();
  const safe = $derived(webAddress(href));
</script>

{#if safe}
  <a class={{ button }} href={safe} target="_blank" rel="noopener noreferrer">
    <span class="text">{@render children()}</span><Icon name="external" /><span class="visually-hidden">
      {` ${t('web.common.new_tab')}`}
    </span>
  </a>
{:else}
  <span class="text">{@render children()}</span>
{/if}

<style>
  a :global(svg) {
    display: inline-block;
    inline-size: 1.125rem;
    block-size: 1.125rem;
    margin-inline-start: 0.375rem;
    vertical-align: -0.2em;
  }

  .text {
    min-inline-size: 0;
    overflow-wrap: anywhere;
  }

  .button {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-block-size: var(--target);
    padding: 0.5rem 1.125rem;
    border: 1px solid var(--accent);
    border-radius: var(--control-radius);
    background: var(--accent);
    color: var(--on-accent);
    font-weight: 600;
    text-decoration: none;
  }

  .button .text {
    overflow-wrap: break-word;
  }

  .button:hover {
    background: color-mix(in srgb, var(--accent) 88%, var(--text));
  }
</style>
