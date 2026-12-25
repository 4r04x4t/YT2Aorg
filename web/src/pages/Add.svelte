<script>
  import { tick, untrack } from 'svelte';
  import AddArchived from '../lib/components/AddArchived.svelte';
  import AddForm from '../lib/components/AddForm.svelte';
  import AddPreview from '../lib/components/AddPreview.svelte';
  import AddResult from '../lib/components/AddResult.svelte';
  import Button from '../lib/components/Button.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import ProgressBar from '../lib/components/ProgressBar.svelte';
  import { announce } from '../lib/announce.svelte.js';
  import { t } from '../lib/language.svelte.js';
  import { adding, discard, follow, takeUp } from '../lib/state/add.svelte.js';
  import { status } from '../lib/state/server.svelte.js';

  /** @type {HTMLElement | undefined} */
  let stage = $state();
  let before = adding.step;
  const preview = $derived(adding.preview);

  takeUp();

  // An event may get lost, so the server is also asked, only less often while events arrive.
  $effect(() => {
    if (adding.step !== 'checking') return undefined;
    // Untracked: the answer replaces the preview, which must not ask the next question at once.
    untrack(follow);
    const timer = setInterval(follow, status.mode === 'live' ? 5000 : 1000);
    return () => clearInterval(timer);
  });

  // An expired preview is not offered any longer.
  $effect(() => {
    const until = adding.step === 'ready' ? preview?.expires_at : null;
    if (!until) return undefined;
    const timer = setTimeout(follow, Math.max(0, Date.parse(until) - Date.now()) + 1000);
    return () => clearTimeout(timer);
  });

  // The next step replaces this one, and the focus goes with it.
  $effect(() => {
    const now = adding.step;
    untrack(() => {
      if (now === before) return;
      before = now;
      if (now === 'checking') announce(t('web.add.checking_note'));
      moveFocus();
    });
  });

  async function moveFocus() {
    await tick();
    const node = stage?.querySelector('[data-focus-target]') ?? stage?.querySelector('textarea');
    if (node instanceof HTMLElement) node.focus();
  }
</script>

<PageHead title={t('web.add.title')} />

<div class="stack wide" bind:this={stage}>
  {#if adding.step === 'checking' && preview}
    <section class="panel padded stack" tabindex="-1" data-focus-target aria-labelledby="checking">
      <p id="checking" class="numbers">
        {t('web.add.checking', {
          done: Math.min(preview.links_checked + 1, preview.links_total),
          total: preview.links_total
        })}
      </p>
      <ProgressBar
        label={t('web.add.preview.title')}
        value={preview.links_checked || null}
        max={preview.links_total}
      />
      <p class="muted">{t('web.add.checking_note')}</p>
      <Button onclick={discard}>{t('web.add.stop')}</Button>
    </section>
  {:else if adding.step === 'ready' && preview}
    <AddPreview {preview} />
  {:else if adding.step === 'archived' && preview}
    <AddArchived {preview} />
  {:else if adding.result}
    <AddResult result={adding.result} />
  {:else}
    <AddForm />
  {/if}
</div>
