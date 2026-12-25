<script>
  import { untrack } from 'svelte';
  import { announce } from '../lib/announce.svelte.js';
  import { asApiError, errorText } from '../lib/api/errors.js';
  import ChannelForm from '../lib/components/ChannelForm.svelte';
  import LinkButton from '../lib/components/LinkButton.svelte';
  import LookUpNotice from '../lib/components/LookUpNotice.svelte';
  import Notice from '../lib/components/Notice.svelte';
  import OuterLink from '../lib/components/OuterLink.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import ProgressBar from '../lib/components/ProgressBar.svelte';
  import { botCheckGuide } from '../lib/docs.js';
  import { hasText, language, t } from '../lib/language.svelte.js';
  import { navigate } from '../lib/location.svelte.js';
  import {
    addition,
    channelPath,
    failureOf,
    followRequest,
    leaveMessage,
    requestChannel,
    takeOutcome
  } from '../lib/state/channels.svelte.js';
  import { status } from '../lib/state/server.svelte.js';
  import { session } from '../lib/state/session.svelte.js';

  /** @typedef {import('../lib/api/types.js').ChannelSettings & {url: string}} Settings */

  let sending = $state(false);
  /** @type {import('../lib/api/errors.js').ApiError | null} */
  let error = $state.raw(null);
  /** @type {{channel: import('../lib/api/types.js').Channel | null} | null} */
  let existing = $state.raw(null);
  const busy = $derived(sending || addition.looking);
  const atField = $derived.by(() => Boolean(error?.field));

  $effect(() => {
    if (!addition.looking) return undefined;
    // Untracked: the answer replaces the request, which must not ask the next question at once.
    untrack(followRequest);
    const timer = setInterval(followRequest, status.mode === 'live' ? 5000 : 1500);
    return () => clearInterval(timer);
  });

  $effect(() => {
    if (!addition.request || addition.looking) return;
    const outcome = takeOutcome();
    if (outcome) finish(outcome);
  });

  /** @param {import('../lib/api/types.js').ChannelRequest} outcome */
  function finish(outcome) {
    if (outcome.state === 'failed') {
      error = failureOf(outcome);
    } else if (outcome.created && outcome.channel) {
      leaveMessage(t('web.form.added'));
      navigate(channelPath(outcome.channel.id), { replace: true });
    } else {
      existing = { channel: outcome.channel };
    }
  }

  /** @param {Settings} settings */
  async function send(settings) {
    error = null;
    existing = null;
    sending = true;
    try {
      await requestChannel(settings);
      announce(t('web.form.looking'));
    } catch (cause) {
      error = asApiError(cause);
    }
    sending = false;
  }
</script>

<p><a class="back" href="/channels">{t('web.channels.title')}</a></p>
<PageHead title={t('web.channels.add')} />

{#if error?.code !== 'not_ready'}<LookUpNotice />{/if}
{#if error && !atField}
  <Notice severity="error" focus>
    <p>{t(errorText(error.code, hasText), /** @type {any} */ (error.params))}</p>
    {#snippet actions()}
      {#if error?.code === 'not_ready' && session.isAdmin}
        <LinkButton href="/setup">{t('web.banner.setup')}</LinkButton>
      {:else if error?.code === 'channel_bot_check' && session.isAdmin}
        <OuterLink href={botCheckGuide(language.current)}>{t('web.site.help')}</OuterLink>
      {/if}
    {/snippet}
  </Notice>
{:else if existing}
  <Notice severity="info" focus>
    <p>{t('web.form.exists')}</p>
    {#snippet actions()}
      {#if existing?.channel}
        <LinkButton href={channelPath(existing.channel.id)}>{t('web.form.exists_open')}</LinkButton>
      {/if}
    {/snippet}
  </Notice>
{/if}
{#if addition.looking}
  <div class="panel padded stack">
    <p>{t('web.form.looking')}</p>
    <ProgressBar label={t('web.form.looking')} />
  </div>
{/if}
<ChannelForm {busy} {error} {send} />

<style>
  .back {
    display: inline-flex;
    align-items: center;
    min-block-size: var(--target);
    margin-block-end: -0.75rem;
  }
</style>
