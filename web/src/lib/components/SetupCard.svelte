<script>
  import { hasText, size, t } from '../language.svelte.js';
  import { setupState } from '../setup.js';
  import CommandBox from './CommandBox.svelte';
  import LinkButton from './LinkButton.svelte';
  import StateLabel from './StateLabel.svelte';

  /** One or two parts of the server that are repaired together. */
  /** @type {{items: import('../api/types.js').SetupItem[]}} */
  let { items } = $props();
  const open = $derived(items.filter((item) => item.state !== 'ready'));
  const commands = $derived([...new Set(open.flatMap((item) => item.commands))]);
  /** On a system we do not know, the server names one command for each package manager. */
  const oneOf = $derived(open.some((item) => item.commands.length > 1));
</script>

<div class="panel padded stack">
  {#each items as item (item.id)}
    <div class="stack tight">
      <div class="row head">
        <h2>{t(`web.setup.${item.id}.title`)}</h2>
        <StateLabel text={setupState(item)} />
      </div>
      {#if item.state !== 'ready'}
        <p>{t(`web.setup.${item.id}.why`)}</p>
        {#if hasText(`web.setup.${item.id}.fix`)}<p>{t(`web.setup.${item.id}.fix`)}</p>{/if}
      {/if}
      {#if item.detail}<p class="muted small mono" dir="ltr">{item.detail}</p>{/if}
      {#if item.free_bytes}<p class="muted small">
          {t('web.setup.free', { free: size(item.free_bytes) })}
        </p>{/if}
    </div>
  {/each}
  {#if open.some((item) => item.id === 'archive_keys')}
    <LinkButton kind="main" href="/settings/archive-keys">{t('web.setup.archive_keys.action')}</LinkButton>
  {:else if commands.length}
    <div class="stack tight">
      <p>{t(oneOf ? 'web.setup.run_one' : 'web.setup.run')}</p>
      {#each commands as command (command)}<CommandBox {command} />{/each}
    </div>
  {/if}
</div>

<style>
  .head {
    justify-content: space-between;
    gap: 0.25rem 1rem;
  }
</style>
