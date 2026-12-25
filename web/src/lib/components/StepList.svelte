<script>
  import { t } from '../language.svelte.js';
  import { steps } from '../problem.js';
  import Icon from './Icon.svelte';

  /**
   * The way of a video from the link to the archive. The line to the next stop fills while the work goes on.
   * @type {{job: import('../api/types.js').Job}}
   */
  let { job } = $props();
  const list = $derived(steps(job));
  const share = $derived.by(() => {
    const { progress } = job;
    return progress?.total_bytes ? Math.min(1, progress.done_bytes / progress.total_bytes) : 0;
  });
</script>

{#if list}
  <div class="frame">
    <h2 class="visually-hidden">{t('web.job.steps')}</h2>
    <ol role="list">
      {#each list as step (step.name)}
        <li
          class={step.state}
          aria-current={step.state === 'current' ? 'step' : undefined}
          style:--share={step.state === 'current' ? share : null}
        >
          <span class="mark">
            {#if step.state === 'done'}<Icon name="good" />{/if}
          </span>
          <span>{t(`web.job.step.${step.name}`)}</span>
        </li>
      {/each}
    </ol>
  </div>
{/if}

<style>
  .frame {
    container-type: inline-size;
    inline-size: 100%;
  }

  ol {
    display: grid;
    grid-template-columns: repeat(5, minmax(0, 1fr));
  }

  li {
    --share: 0;
    position: relative;
    display: grid;
    justify-items: center;
    align-content: start;
    gap: 0.375rem;
    font-size: 0.8125rem;
    line-height: 1.25;
    text-align: center;
    color: var(--muted);
  }

  /* The line to the next stop. */
  li:not(:last-child)::after {
    content: '';
    position: absolute;
    inset-block-start: 0.8125rem;
    inset-inline-start: calc(50% + 1.125rem);
    inline-size: calc(100% - 2.25rem);
    block-size: 0.1875rem;
    border-radius: 1rem;
    background: linear-gradient(
      to right,
      var(--accent) calc(var(--share) * 100%),
      var(--line) calc(var(--share) * 100%)
    );
  }

  li.done:not(:last-child)::after {
    background: var(--accent);
  }

  .mark {
    display: grid;
    place-items: center;
    inline-size: 1.75rem;
    block-size: 1.75rem;
    border: 0.125rem solid var(--border);
    border-radius: 50%;
    background: var(--surface);
  }

  .mark :global(svg) {
    inline-size: 1rem;
    block-size: 1rem;
    stroke-width: 2.6;
  }

  .done .mark {
    border-color: var(--accent);
    background: var(--accent);
    color: var(--on-accent);
  }

  .current {
    color: var(--text);
    font-weight: 650;
  }

  .current .mark {
    border-color: var(--accent);
    border-width: 0.5rem;
  }

  /* Narrow, or with large text: from top to bottom. */
  @container (max-width: 21rem) {
    ol {
      grid-template-columns: minmax(0, 1fr);
      gap: 0.75rem;
    }

    li {
      grid-template-columns: auto minmax(0, 1fr);
      justify-items: start;
      align-items: center;
      gap: 0.75rem;
      font-size: 0.9375rem;
      text-align: start;
    }

    li:not(:last-child)::after {
      display: none;
    }
  }
</style>
