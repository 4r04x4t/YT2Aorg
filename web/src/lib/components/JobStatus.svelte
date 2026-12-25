<script>
  import { botCheckGuide } from '../docs.js';
  import { itemAddress } from '../format.js';
  import { hasText, language, moment, n, t } from '../language.svelte.js';
  import { botTakesLogin, explain, hasGap, isActive, needsUser, waiting, whileWaiting } from '../problem.js';
  import { status } from '../state/server.svelte.js';
  import { session } from '../state/session.svelte.js';
  import CommandBox from './CommandBox.svelte';
  import JobProgress from './JobProgress.svelte';
  import LinkButton from './LinkButton.svelte';
  import Notice from './Notice.svelte';
  import OuterLink from './OuterLink.svelte';
  import SiteResume from './SiteResume.svelte';

  /** The most important thing about a job: how far it is, what stops it, or where the video is now. */
  /** @type {{job: import('../api/types.js').Job}} */
  let { job } = $props();

  const hour = 3_600_000;
  const problem = $derived(explain(job, session.isAdmin, hasText));
  const plan = $derived(waiting(job, status.server, Date.now(), session.isAdmin));
  const checked = $derived(['bot_check', 'rate_limited'].includes(job.problem?.key ?? '') && session.isAdmin);
  const advice = $derived(job.problem ? whileWaiting(job.problem.key, session.isAdmin, hasText) : null);
  const item = $derived(itemAddress(job.item_url));
  const stopped = $derived(needsUser(job));
  const young = $derived(job.finished_at !== null && Date.now() - Date.parse(job.finished_at) < hour);
  const live = $derived(job.live ?? null);
  const inBot = $derived(botTakesLogin(job, session.data, status.server));
</script>

{#if isActive(job)}
  <div class="panel padded stack">
    <JobProgress {job} full />
    {#if plan && problem}
      <Notice severity="warning" title={t(problem.reason)}>
        <p>{t(plan.key, plan.time ? { time: moment(plan.time) } : {})}</p>
        {#if advice}<p><strong>{t('web.common.next_step')}</strong> {t(advice)}</p>{/if}
      </Notice>
    {/if}
    {#if live}
      <div class="stack tight">
        {#if live.parts_uploaded}<p>{n('web.job.live.parts', live.parts_uploaded)}</p>{/if}
        {#if live.from_start}
          <p class="muted">{t('web.job.live.from_start')}</p>
        {:else if live.first_captured_at}
          <p class="muted">{t('web.job.live.late', { time: moment(live.first_captured_at) })}</p>
        {/if}
      </div>
    {/if}
  </div>
{:else if stopped && problem}
  <Notice severity={job.state === 'needs_session' ? 'warning' : 'error'} title={t(problem.reason)}>
    {#if problem.item && item}
      <p><OuterLink href={item}>{t('web.job.fact.item')}</OuterLink></p>
    {/if}
    {#if problem.step}<p><strong>{t('web.common.next_step')}</strong> {t(problem.step)}</p>{/if}
    {#if job.state !== 'needs_session'}<p>{t('web.job.never')}</p>{/if}
    {#if problem.login && problem.command}<p>{t('web.problem.login.command')}</p>{/if}
    {#if problem.command}<div class="command"><CommandBox command={problem.command} /></div>{/if}
    {#if problem.login && inBot}
      <p>{t(problem.command ? 'web.problem.login.or_bot' : 'web.problem.login.bot')}</p>
    {/if}
    {#snippet actions()}
      {#if problem.keys}
        <LinkButton href="/settings/archive-keys">{t('web.notice.archive_keys.action')}</LinkButton>
      {/if}
      {#if problem.login && session.isAdmin}
        <OuterLink href={botCheckGuide(language.current)}>{t('web.site.help')}</OuterLink>
      {/if}
    {/snippet}
  </Notice>
{:else if plan}
  <Notice severity={problem ? 'warning' : 'info'} title={problem ? t(problem.reason) : undefined}>
    <p>{t(plan.key, plan.time ? { time: moment(plan.time) } : {})}</p>
    {#if advice}
      <p><strong>{t('web.common.next_step')}</strong> {t(advice)}</p>
      {#if problem?.command}<div class="command"><CommandBox command={problem.command} /></div>{/if}
    {/if}
    {#snippet actions()}
      {#if problem?.keys && job.problem?.on_hold}
        <LinkButton href="/settings/archive-keys">{t('web.notice.archive_keys.action')}</LinkButton>
      {/if}
      {#if checked && plan.time}<SiteResume site={job.site} />{/if}
    {/snippet}
  </Notice>
{:else if job.state === 'skipped' && problem}
  <Notice severity="info" title={t(problem.reason)}>
    {#if problem.step}<p>{t(problem.step)}</p>{/if}
    {#if problem.command}<div class="command"><CommandBox command={problem.command} /></div>{/if}
    {#if item}<p><OuterLink href={item}>{t('web.job.open_item')}</OuterLink></p>{/if}
  </Notice>
{:else if job.state === 'cancelled' && job.kind === 'live'}
  <Notice severity="info" title={t('web.job.cancelled_live.title')}>
    <p>{t('web.job.cancelled_live.text')}</p>
    {#if item}<p><OuterLink href={item}>{t('web.job.open_item')}</OuterLink></p>{/if}
  </Notice>
{:else if job.state === 'done' && item}
  <div class="stack">
    <OuterLink href={item} button>{t('web.job.open_item')}</OuterLink>
    {#if young}<p class="muted">{t('web.job.processing')}</p>{/if}
    {#if live && !live.from_start && live.first_captured_at}
      <p class="muted">{t('web.job.live.late', { time: moment(live.first_captured_at) })}</p>
    {/if}
  </div>
{/if}
{#if hasGap(job) && problem}
  <Notice severity="warning" title={t(problem.reason)}>
    {#if problem.step}<p>{t(problem.step)}</p>{/if}
  </Notice>
{/if}

<style>
  .command {
    margin-block-start: 0.75rem;
  }
</style>
