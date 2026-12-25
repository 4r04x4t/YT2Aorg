<script>
  /**
   * A native progress bar. Without a value it says "something happens, nobody knows how far".
   * @type {{label: string, value?: number | null, max?: number | null}}
   */
  let { label, value = null, max = null } = $props();
  const known = $derived(value !== null && max !== null && max > 0);
</script>

{#if known}
  <progress aria-label={label} value={Math.min(value ?? 0, max ?? 1)} max={max ?? 1}></progress>
{:else}
  <progress aria-label={label}></progress>
{/if}

<style>
  progress {
    appearance: none;
    display: block;
    container-type: inline-size;
    inline-size: 100%;
    block-size: 0.5rem;
    border: 0 solid;
    border-radius: 1rem;
    overflow: clip;
    background: var(--line);
    color: var(--accent);
  }

  progress::-webkit-progress-bar {
    background: transparent;
  }

  progress::-webkit-progress-value {
    background: var(--accent);
    border-radius: 1rem;
    transition: inline-size 0.6s linear;
  }

  progress::-moz-progress-bar {
    background: var(--accent);
    border-radius: 1rem;
  }

  progress:indeterminate::-webkit-progress-value {
    animation: slide 1.8s linear infinite;
  }

  progress:indeterminate::-moz-progress-bar {
    animation: slide 1.8s linear infinite;
  }

  @keyframes slide {
    from {
      inline-size: 30%;
      margin-right: auto;
      translate: -100%;
    }

    to {
      inline-size: 30%;
      margin-right: auto;
      translate: 100cqi;
    }
  }

  /* A resting stripe in the middle: still "in progress", but nothing moves. */
  @media (prefers-reduced-motion: reduce) {
    progress:indeterminate::-webkit-progress-value {
      animation: rest 1s infinite;
      transition: none;
    }

    progress:indeterminate::-moz-progress-bar {
      animation: rest 1s infinite;
    }
  }

  @keyframes rest {
    from,
    to {
      inline-size: 30%;
      margin-right: auto;
      translate: 35cqi;
    }
  }

  @media (forced-colors: active) {
    progress {
      border: 1px solid CanvasText;
    }

    progress::-webkit-progress-value {
      background: Highlight;
    }

    progress::-moz-progress-bar {
      background: Highlight;
    }
  }
</style>
