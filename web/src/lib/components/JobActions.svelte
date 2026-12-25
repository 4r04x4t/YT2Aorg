<script>
  import { announce } from '../announce.svelte.js';
  import { asApiError, errorText } from '../api/errors.js';
  import { hasText, t } from '../language.svelte.js';
  import { isActive, needsUser } from '../problem.js';
  import { changeJob } from '../state/jobs.svelte.js';
  import Button from './Button.svelte';
  import ConfirmDialog from './ConfirmDialog.svelte';
  import Notice from './Notice.svelte';

  /** @type {{job: import('../api/types.js').Job, changed: (job: import('../api/types.js').Job) => void}} */
  let { job, changed } = $props();
  /** @type {'retry' | 'cancel' | null} */
  let busy = $state(null);
  /** @type {{text: string, good: boolean, waits?: boolean} | null} */
  let outcome = $state(null);
  /** @type {ConfirmDialog | undefined} */
  let dialog = $state();
  const stopped = $derived(needsUser(job));
  const waits = $derived(job.state === 'queued' || isActive(job));

  /** @param {'retry' | 'cancel'} action */
  async function run(action) {
    busy = action;
    outcome = null;
    try {
      changed(await changeJob(job.id, action));
      const text = t(action === 'retry' ? 'web.job.retried' : 'web.job.cancelled');
      outcome = { text, good: true, waits };
      announce(text);
    } catch (cause) {
      const { code, params } = asApiError(cause);
      outcome = { text: t(errorText(code, hasText), params), good: false };
    }
    busy = null;
  }
</script>

<!-- "The job is in the queue again" is wrong as soon as the job has ended. -->
{#if outcome && (!outcome.good || outcome.waits === waits)}
  <Notice severity={outcome.good ? 'good' : 'error'} focus><p>{outcome.text}</p></Notice>
{/if}
{#if job.can_retry || job.can_cancel}
  <div class="row">
    {#if job.can_retry}
      <Button kind="main" write busy={busy === 'retry'} disabled={busy !== null} onclick={() => run('retry')}>
        {t('web.job.retry')}
      </Button>
    {/if}
    {#if job.can_cancel}
      <Button
        kind="danger"
        write
        busy={busy === 'cancel'}
        disabled={busy !== null}
        onclick={() => dialog?.open()}
      >
        {t(stopped ? 'web.job.give_up' : 'web.job.cancel')}
      </Button>
    {/if}
  </div>
{/if}
<ConfirmDialog
  bind:this={dialog}
  title={t('web.job.confirm.title')}
  text={t(job.kind === 'live' && waits ? 'web.job.confirm.text_live' : 'web.job.confirm.text')}
  yes={t('web.job.confirm.yes')}
  no={t('web.job.confirm.no')}
  onyes={() => run('cancel')}
/>
