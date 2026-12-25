<script>
  import Icon from './Icon.svelte';

  /** A link to a page that is the next thing to do. */
  /** @type {{href: string, kind?: 'main' | 'plain', icon?: string, children: import('svelte').Snippet}} */
  let { href, kind = 'plain', icon, children } = $props();
</script>

<a class={kind} {href}>
  {#if icon}<Icon name={icon} />{/if}
  <span>{@render children()}</span>
</a>

<style>
  a {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 0.5rem;
    min-block-size: var(--target);
    padding: 0.5rem 1.125rem;
    border: 1px solid var(--border);
    border-radius: var(--control-radius);
    background: var(--surface);
    color: var(--text);
    font-weight: 600;
    text-align: center;
    text-decoration: none;
  }

  a:hover {
    border-color: var(--text);
  }

  .main {
    border-color: var(--accent);
    background: var(--accent);
    color: var(--on-accent);
  }

  .main:hover {
    border-color: var(--accent);
    background: color-mix(in srgb, var(--accent) 88%, var(--text));
  }
</style>
