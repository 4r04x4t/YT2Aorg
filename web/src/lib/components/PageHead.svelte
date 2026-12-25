<script>
  import { tick } from 'svelte';
  import { t } from '../language.svelte.js';
  import { here } from '../location.svelte.js';

  /**
   * The one main heading. A new page tells its name to the browser tab and to screen readers: the focus
   * moves here when a link led to it.
   * @type {{title: string, foreign?: boolean, children?: import('svelte').Snippet}}
   */
  let { title, foreign = false, children } = $props();

  /** @param {HTMLElement} heading */
  function arrive(heading) {
    if (!here.moved) return;
    const top = here.takeScroll();
    heading.focus({ preventScroll: true });
    tick().then(() => window.scrollTo(0, top));
  }
</script>

<svelte:head><title>{title} – {t('web.app.title')}</title></svelte:head>

<div class="head">
  <h1 tabindex="-1" class={{ foreign }} dir={foreign ? 'auto' : undefined} {@attach arrive}>{title}</h1>
  {@render children?.()}
</div>

<style>
  .head {
    display: grid;
    gap: 0.5rem;
    justify-items: start;
    grid-template-columns: minmax(0, 1fr);
  }
</style>
