<script>
  /** @type {{title: string, children?: import('svelte').Snippet, actions?: import('svelte').Snippet}} */
  let { title, children, actions } = $props();
</script>

<div class="empty">
  <p class="title">{title}</p>
  {#if children}<div class="muted prose">{@render children()}</div>{/if}
  {#if actions}<div class="row">{@render actions()}</div>{/if}
</div>

<style>
  .empty {
    display: grid;
    justify-items: start;
    gap: 0.75rem;
    inline-size: 100%;
    padding: 1.5rem;
    border: 1px dashed var(--border);
    border-radius: var(--panel-radius);
  }

  .title {
    font-size: var(--lead);
    font-weight: 650;
  }
</style>
