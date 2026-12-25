<script>
  import { percent, size, span, t } from '../language.svelte.js';
  import { stateText } from '../problem.js';
  import ProgressBar from './ProgressBar.svelte';

  /**
   * How far a running job is. "full" adds speed, rest time and the explanations.
   * @type {{job: import('../api/types.js').Job, full?: boolean}}
   */
  let { job, full = false } = $props();
  const progress = $derived(job.progress);
  const total = $derived(progress?.total_bytes ?? null);
  const label = $derived(t(stateText(job)));
</script>

<div class="progress">
  <ProgressBar {label} value={progress?.done_bytes} max={total} />
  {#if progress}
    <p class="numbers small muted">
      {#if total}
        <span class="share">{percent(Math.min(1, progress.done_bytes / total))}</span>
        <span>{t('web.job.progress.known', { done: size(progress.done_bytes), total: size(total) })}</span>
      {:else}
        <span>{t('web.job.progress.unknown', { done: size(progress.done_bytes) })}</span>
      {/if}
      {#if full && progress.bytes_per_second}
        <span>{t('web.job.progress.speed', { speed: size(progress.bytes_per_second) })}</span>
      {/if}
      {#if progress.seconds_left}
        <span>{t('web.job.progress.left', { time: span(progress.seconds_left) })}</span>
      {/if}
    </p>
  {/if}
  {#if full && job.state === 'downloading' && job.kind === 'video' && job.streams}
    <p class="small muted">{t('web.job.progress.file')}</p>
  {/if}
</div>

<style>
  .progress {
    display: grid;
    gap: 0.375rem;
    inline-size: 100%;
  }

  .numbers {
    display: flex;
    flex-wrap: wrap;
    gap: 0 1rem;
  }

  .share {
    font-weight: 650;
    color: var(--text);
  }
</style>
