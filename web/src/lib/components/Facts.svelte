<script>
  /** Names and values, one pair per line. Long technical names stand above their values on a phone. */
  /** @type {{long?: boolean, children: import('svelte').Snippet}} */
  let { long = false, children } = $props();
</script>

<div class="frame"><dl class={['panel lines', { long }]}>{@render children()}</dl></div>

<style>
  .frame {
    container-type: inline-size;
    inline-size: 100%;
  }

  dl > :global(div) {
    display: grid;
    gap: 0 1rem;
    padding: 0.625rem 1rem;
  }

  dl :global(dt) {
    color: var(--muted);
  }

  dl :global(dd) {
    min-inline-size: 0;
    overflow-wrap: anywhere;
  }

  @container (min-width: 20rem) {
    dl:not(.long) > :global(div) {
      grid-template-columns: 8.75rem minmax(0, 1fr);
    }
  }

  @container (min-width: 38rem) {
    dl > :global(div),
    dl:not(.long) > :global(div) {
      grid-template-columns: 14rem minmax(0, 1fr);
      padding-inline: 1.5rem;
    }
  }
</style>
