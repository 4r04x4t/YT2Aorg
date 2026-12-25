<script>
  import Icon from './Icon.svelte';

  /**
   * @typedef {object} Props
   * @property {'error' | 'warning' | 'info' | 'good'} [severity]
   * @property {string} [title]
   * @property {boolean} [heading] the title is a heading of the page
   * @property {boolean} [focus] takes the focus when it appears, because it is the answer to an action
   * @property {import('svelte').Snippet} [children]
   * @property {import('svelte').Snippet} [actions]
   */
  /** @type {Props} */
  let { severity = 'info', title, heading = false, focus = false, children, actions } = $props();

  /** @param {HTMLElement} node */
  function appear(node) {
    if (focus) node.focus();
  }
</script>

<div class="notice {severity}" tabindex="-1" data-focus-target {@attach appear}>
  <Icon name={severity} />
  <div class="body">
    {#if title && heading}<h3>{title}</h3>{:else if title}<p class="title">{title}</p>{/if}
    {#if children}<div class="text">{@render children()}</div>{/if}
    {#if actions}<div class="row actions">{@render actions()}</div>{/if}
  </div>
</div>

<style>
  .notice {
    --tone: var(--muted);
    --tint: var(--surface);
    display: flex;
    gap: 0.75rem;
    inline-size: 100%;
    padding: 0.875rem 1rem;
    border-radius: var(--panel-radius);
    background: var(--tint);
    border: 1px solid color-mix(in srgb, var(--tone) 30%, var(--tint));
  }

  .notice > :global(svg) {
    margin-block-start: 0.0625rem;
    color: var(--tone);
  }

  .error {
    --tone: var(--danger);
    --tint: var(--danger-tint);
  }

  .warning {
    --tone: var(--warning);
    --tint: var(--warning-tint);
  }

  .good {
    --tone: var(--good);
    --tint: var(--good-tint);
  }

  .body {
    flex: 1;
    min-inline-size: 0;
    max-inline-size: 42rem;
  }

  .title {
    font-weight: 650;
  }

  .text :global(p + p) {
    margin-block-start: 0.5rem;
  }

  .actions {
    margin-block-start: 0.75rem;
  }

  .actions:not(:has(*)) {
    display: none;
  }
</style>
