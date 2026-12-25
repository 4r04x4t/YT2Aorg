<script>
  import { t } from '../language.svelte.js';

  /** Grey lines in the shape of a list. They come after a moment, so that a quick answer does not flicker. */
  /** @type {{rows?: number}} */
  let { rows = 3 } = $props();
  const numbers = $derived(Array.from({ length: rows }, (_, index) => index));
</script>

<div class="skeleton panel lines" aria-busy="true">
  <span class="visually-hidden">{t('web.common.loading')}</span>
  {#each numbers as number (number)}
    <div class="padded"><span class="bar"></span><span class="bar short"></span></div>
  {/each}
</div>

<style>
  .skeleton {
    inline-size: 100%;
    animation: appear 0.01s linear 0.3s both;
  }

  .bar {
    display: block;
    block-size: 0.875rem;
    margin-block: 0.375rem;
    border-radius: 0.25rem;
    background: var(--line);
  }

  .short {
    inline-size: 45%;
  }

  @keyframes appear {
    from {
      visibility: hidden;
    }

    to {
      visibility: visible;
    }
  }
</style>
