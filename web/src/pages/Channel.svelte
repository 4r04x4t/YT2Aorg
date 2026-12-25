<script>
  import { onDestroy } from 'svelte';
  import { announce } from '../lib/announce.svelte.js';
  import { asApiError, errorText } from '../lib/api/errors.js';

  import Button from '../lib/components/Button.svelte';
  import ChannelForm from '../lib/components/ChannelForm.svelte';
  import ChannelNumbers from '../lib/components/ChannelNumbers.svelte';
  import ChannelVideos from '../lib/components/ChannelVideos.svelte';
  import ConfirmDialog from '../lib/components/ConfirmDialog.svelte';
  import LoadError from '../lib/components/LoadError.svelte';
  import Notice from '../lib/components/Notice.svelte';
  import OuterLink from '../lib/components/OuterLink.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import Skeleton from '../lib/components/Skeleton.svelte';
  import StateLabel from '../lib/components/StateLabel.svelte';
  import { shortAddress } from '../lib/format.js';
  import { hasText, t } from '../lib/language.svelte.js';
  import { navigate } from '../lib/location.svelte.js';
  import { channelPath, leaveMessage, takeMessage } from '../lib/state/channels.svelte.js';
  import { keepFresh } from '../lib/state/resource.svelte.js';
  import { api } from '../lib/state/session.svelte.js';

  /** @typedef {import('../lib/api/types.js').Channel} Channel */
  /** @typedef {import('../lib/api/errors.js').ApiError} ApiError */

  /** @type {{id: string}} */
  let { id } = $props();
  // The page is made anew for every address.
  // svelte-ignore state_referenced_locally
  const path = channelPath(id);
  /** @type {ReturnType<typeof keepFresh<Channel>>} */
  const resource = keepFresh((signal) => api.get(path, { signal }), { topics: ['channels'] });
  const channel = $derived(resource.data);
  const gone = $derived(resource.error?.code === 'not_found');
  /** @type {'state' | 'remove' | 'save' | null} */
  let busy = $state(null);
  /** @type {{text: string, good: boolean} | null} */
  let outcome = $state(null);
  /** @type {ApiError | null} */
  let formError = $state.raw(null);
  /** Grows after a change, so that the form shows what the server made of it. */
  let version = $state(0);
  /** @type {ConfirmDialog | undefined} */
  let dialog = $state();
  let left = false;
  onDestroy(() => (left = true));

  const message = takeMessage();
  if (message) {
    outcome = { text: message, good: true };
    announce(message);
  }

  /**
   * @param {'state' | 'remove' | 'save'} what
   * @param {() => Promise<string>} work returns the text for the result
   */
  async function run(what, work) {
    busy = what;
    outcome = null;
    formError = null;
    try {
      const text = await work();
      if (!left) {
        outcome = { text, good: true };
        announce(text);
      }
    } catch (cause) {
      const error = asApiError(cause);
      if (what === 'save' && error.field) formError = error;
      else outcome = { text: t(errorText(error.code, hasText), error.params), good: false };
    }
    busy = null;
  }

  /** @param {boolean} paused */
  const setPaused = (paused) =>
    run('state', async () => {
      resource.set(await api.write('POST', `${path}/${paused ? 'pause' : 'resume'}`));
      return t(paused ? 'web.channels.paused' : 'web.channels.resumed');
    });

  const remove = () =>
    run('remove', async () => {
      await api.write('DELETE', path);
      leaveMessage(t('web.channels.removed'));
      left = true;
      navigate('/channels', { replace: true });
      return '';
    });

  /** @type {(settings: object, changes: object) => Promise<void>} */
  const save = (_settings, changes) =>
    run('save', async () => {
      if (Object.keys(changes).length) resource.set(await api.write('PATCH', path, changes));
      version += 1;
      return t('web.channels.saved');
    });
</script>

<p><a class="back" href="/channels">{t('web.channels.title')}</a></p>

{#if gone}
  <PageHead title={t('web.channel.missing.title')}><p>{t('web.channel.missing.step')}</p></PageHead>
{:else}
  <PageHead
    title={channel ? (channel.name ?? shortAddress(channel.url)) : t('web.channels.title')}
    foreign={channel !== null}
  >
    {#if channel}
      {#if channel.name}<p class="muted small foreign" dir="ltr">{shortAddress(channel.url)}</p>{/if}
      <p class="state"><StateLabel text="web.channels.state.{channel.state}" /></p>
      <ChannelNumbers {channel} />
      <OuterLink href={channel.url}>{t('web.job.open_source')}</OuterLink>
    {/if}
  </PageHead>
  {#if outcome}
    <Notice severity={outcome.good ? 'good' : 'error'} focus={!message}><p>{outcome.text}</p></Notice>
  {/if}
  {#if channel?.nobody_keeps}
    <Notice severity="warning"><p>{t('web.add.collection.vanishes')}</p></Notice>
  {/if}
  {#if channel?.skips_streams}
    <Notice severity="warning"><p>{t('web.channels.skips_streams')}</p></Notice>
  {/if}
  {#if channel}
    <div class="row">
      <Button
        write
        busy={busy === 'state'}
        disabled={busy !== null}
        onclick={() => setPaused(!channel.paused)}
      >
        {t(channel.paused ? 'web.channels.resume' : 'web.channels.pause')}
      </Button>
      <Button
        kind="danger"
        write
        busy={busy === 'remove'}
        disabled={busy !== null}
        onclick={() => dialog?.open()}
      >
        {t('web.channels.remove')}
      </Button>
    </div>
    <ChannelVideos {path} checked={channel.last_checked_at !== null} />
    <section class="stack">
      <h2>{t('web.channel.settings')}</h2>
      {#key version}
        <ChannelForm settings={channel} busy={busy === 'save'} error={formError} send={save} />
      {/key}
    </section>
    <ConfirmDialog
      bind:this={dialog}
      title={t('web.channels.confirm.title')}
      text={t('web.channels.confirm.text')}
      yes={t('web.channels.confirm.yes')}
      no={t('web.channels.confirm.no')}
      onyes={remove}
    />
  {:else if resource.error}
    <LoadError error={resource.error} retry={resource.reload} />
  {:else}
    <Skeleton rows={4} />
  {/if}
{/if}

<style>
  .back {
    display: inline-flex;
    align-items: center;
    min-block-size: var(--target);
    margin-block-end: -0.75rem;
  }

  .state {
    font-size: var(--lead);
  }
</style>
