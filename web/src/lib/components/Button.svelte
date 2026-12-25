<script>
  import { status } from '../state/server.svelte.js';
  import Icon from './Icon.svelte';

  /**
   * @typedef {object} Props
   * @property {'main' | 'plain' | 'danger' | 'quiet'} [kind]
   * @property {'button' | 'submit'} [type]
   * @property {boolean} [write] needs the server, so it rests while nobody answers
   * @property {boolean} [busy]
   * @property {boolean} [disabled]
   * @property {string} [busyText]
   * @property {string} [icon]
   * @property {string} [describedby]
   * @property {() => void} [onclick]
   * @property {import('svelte').Snippet} children
   */
  /** @type {Props} */
  let {
    kind = 'plain',
    type = 'button',
    write = false,
    busy = false,
    disabled = false,
    busyText,
    icon,
    describedby,
    onclick,
    children
  } = $props();

  const resting = $derived(busy || disabled || (write && status.offline));

  /** A resting button keeps the focus and its place for screen readers; it only does nothing. */
  /** @param {MouseEvent} event */
  function press(event) {
    if (resting) event.preventDefault();
    else onclick?.();
  }
</script>

<button
  class={kind}
  {type}
  aria-disabled={resting || undefined}
  aria-describedby={describedby}
  onclick={press}
>
  {#if icon}<Icon name={icon} />{/if}
  <span>
    {#if busy && busyText}{busyText}{:else}{@render children()}{/if}
  </span>
</button>

<style>
  button {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 0.5rem;
    min-block-size: var(--target);
    min-inline-size: var(--target);
    padding: 0.5rem 1.125rem;
    border: 1px solid var(--border);
    border-radius: var(--control-radius);
    background: var(--surface);
    color: var(--text);
    font-weight: 600;
    text-align: center;
    cursor: pointer;
  }

  button:hover {
    border-color: var(--text);
  }

  button:active {
    background: var(--line);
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

  .danger {
    border-color: var(--danger);
    color: var(--danger);
  }

  .danger:hover {
    border-color: var(--danger);
    background: var(--danger-tint);
  }

  .quiet {
    border-color: transparent;
    background: transparent;
    color: var(--accent);
    padding-inline: 0.75rem;
  }

  .quiet:hover {
    border-color: transparent;
    text-decoration: underline;
  }

  button[aria-disabled='true'] {
    border-color: var(--line);
    background: var(--line);
    color: var(--muted);
    cursor: default;
    text-decoration: none;
  }
</style>
