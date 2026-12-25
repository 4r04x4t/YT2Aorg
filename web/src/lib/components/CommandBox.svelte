<script>
  import { announce } from '../announce.svelte.js';
  import { t } from '../language.svelte.js';
  import Button from './Button.svelte';

  /** A command for the terminal, exactly as the server wrote it. */
  /** @type {{command: string}} */
  let { command } = $props();

  /** @type {'idle' | 'copied' | 'failed'} */
  let result = $state('idle');
  /** @type {HTMLElement | undefined} */
  let box = $state();
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  let timer;

  async function copy() {
    clearTimeout(timer);
    result = (await write()) ? 'copied' : 'failed';
    if (result === 'failed') selectAll();
    announce(t(result === 'copied' ? 'web.common.copied' : 'web.common.copy_failed'));
    if (result === 'copied') timer = setTimeout(() => (result = 'idle'), 4000);
  }

  /** Outside of HTTPS and 127.0.0.1 there is no clipboard for scripts. */
  async function write() {
    try {
      await navigator.clipboard.writeText(command);
      return true;
    } catch {
      return false;
    }
  }

  function selectAll() {
    if (box) window.getSelection()?.selectAllChildren(box);
  }
</script>

<div class="command">
  <code dir="ltr" translate="no" bind:this={box}>{command}</code>
  <Button icon={result === 'copied' ? 'good' : 'copy'} onclick={copy}>
    {t(result === 'copied' ? 'web.common.copied' : 'web.common.copy')}
  </Button>
</div>
{#if result === 'failed'}<p class="small">{t('web.common.copy_failed')}</p>{/if}

<style>
  .command {
    display: flex;
    flex-wrap: wrap;
    gap: 0.75rem;
    align-items: center;
    inline-size: 100%;
    padding: 0.625rem 0.625rem 0.625rem 1rem;
    border: 1px solid var(--line);
    border-radius: var(--control-radius);
    background: var(--background);
  }

  code {
    flex: 1 1 14rem;
    min-inline-size: 0;
    white-space: pre-wrap;
    user-select: all;
  }
</style>
