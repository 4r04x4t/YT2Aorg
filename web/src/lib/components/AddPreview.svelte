<script>
  import { errorText } from '../api/errors.js';
  import { chosenCollection } from '../collection.js';
  import { focusFirstError } from '../focus.js';
  import { dateTime, day, hasText, n, size, t } from '../language.svelte.js';
  import { adding, archive, discard } from '../state/add.svelte.js';
  import Button from './Button.svelte';
  import CollectionPicker from './CollectionPicker.svelte';
  import ExtrasPicker from './ExtrasPicker.svelte';
  import Icon from './Icon.svelte';
  import Notice from './Notice.svelte';
  import PreviewVideos from './PreviewVideos.svelte';
  import RefusedLinks from './RefusedLinks.svelte';

  /** @type {{preview: import('../api/types.js').Preview}} */
  let { preview } = $props();

  const several = $derived(preview.video_count > 1);
  /** @type {'configured' | 'community' | 'public' | 'test' | 'own' | null} */
  // svelte-ignore state_referenced_locally
  let choice = $state(preview.collection ? 'configured' : preview.video_count > 1 ? null : 'community');
  let own = $state('');
  // svelte-ignore state_referenced_locally
  let streams = $state(preview.streams);
  // svelte-ignore state_referenced_locally
  let comments = $state(preview.extras?.comments ?? 'off');
  // svelte-ignore state_referenced_locally
  let chat = $state(preview.extras?.chat ?? 'off');
  /** @type {string | null} */
  let wrong = $state(null);
  /** @type {HTMLFormElement | undefined} */
  let form = $state();

  const error = $derived(adding.error);
  const byCollection = $derived(error?.field === 'collection');
  const collectionError = $derived(
    wrong ? t(wrong) : error && byCollection ? t(errorText(error.code, hasText)) : null
  );

  /** @param {SubmitEvent} event */
  async function submit(event) {
    event.preventDefault();
    const { collection, problem } = chosenCollection(choice, own, preview.collection);
    wrong = problem;
    if (!problem) await archive({ collection, streams, ...changedExtras() });
    if (problem || adding.error?.field === 'collection') await showError();
  }

  /** What nobody changed stays with the server: only the job sees whether an ended stream has a chat. */
  function changedExtras() {
    /** @type {{comments?: string, chat?: string}} */
    const changed = {};
    if (preview.extras && comments !== preview.extras.comments) changed.comments = comments;
    if (preview.extras && chat !== preview.extras.chat) changed.chat = chat;
    return changed;
  }

  async function showError() {
    await focusFirstError(form);
    const first = form?.querySelector('input[name="collection"]:not(:disabled)');
    if (choice === null && first instanceof HTMLElement) first.focus();
  }
</script>

<section class="stack">
  <div class="stack tight">
    <h2 tabindex="-1" data-focus-target>{t('web.add.preview.title')}</h2>
    <p class="numbers">
      {n('web.add.preview.videos', preview.video_count)},
      {preview.size_bytes === null
        ? t('web.add.preview.size_unknown')
        : t('web.add.preview.size', { size: size(preview.size_bytes) })}
    </p>
    {#if preview.archived_count}
      <p>{n('web.add.preview.archived', preview.archived_count, { total: preview.video_count })}</p>
    {/if}
    {#if preview.archived_unsure}<p>{t('web.add.preview.archived_unsure')}</p>{/if}
    {#each preview.pauses as { site, until } (site)}
      <Notice severity="warning">
        <p>{t('web.add.preview.site_paused', { site, time: dateTime(until) })}</p>
      </Notice>
    {/each}
    {#if preview.deletion}
      <p>
        {t(
          preview.deletion.earliest === preview.deletion.latest
            ? 'web.add.preview.deletion_on'
            : 'web.add.preview.deletion_between',
          {
            started: day(preview.deletion.started_at ?? preview.deletion.earliest),
            earliest: day(preview.deletion.earliest),
            latest: day(preview.deletion.latest)
          }
        )}
      </p>
    {/if}
  </div>
  <PreviewVideos videos={preview.videos} more={preview.videos_more} />
  <RefusedLinks refused={preview.refused} more={preview.refused_more} />
</section>

<form class="stack wide" novalidate onsubmit={submit} oninput={() => (wrong = null)} bind:this={form}>
  <CollectionPicker
    bind:choice
    bind:own
    configured={preview.collection}
    {several}
    vanishes={preview.site_deletes}
    error={collectionError}
  />
  <fieldset aria-describedby="streams-help">
    <legend><h2>{t('web.add.streams.title')}</h2></legend>
    <p class="muted" id="streams-help">{t('web.add.streams.help')}</p>
    {#each ['mux', 'separate'] as name (name)}
      <label class="choice">
        <input type="radio" name="streams" value={name} bind:group={streams} />
        <span>{t(`web.add.streams.${name}`)}</span>
      </label>
    {/each}
  </fieldset>
  {#if preview.extras}
    <ExtrasPicker
      bind:comments
      bind:chat
      limits={preview.extras.comment_limits}
      count={preview.extras.comment_count}
      recording={preview.extras.recording}
      emotes={preview.extras.emotes}
      noComments={preview.extras.no_comments}
      noChat={preview.extras.no_chat}
    />
  {/if}
  <div class="stack">
    <p class="public"><Icon name="info" /><span>{t('web.add.public')}</span></p>
    {#if error && !byCollection}
      <Notice severity="error" focus>
        <p>{t(errorText(error.code, hasText), /** @type {any} */ (error.params))}</p>
      </Notice>
    {/if}
    <div class="row">
      <Button type="submit" kind="main" write busy={adding.busy} busyText={t('web.add.submitting')}>
        {n('web.add.submit', preview.open_count)}
      </Button>
      <Button onclick={discard}>{t('web.add.discard')}</Button>
    </div>
  </div>
</form>

<style>
  .public {
    display: flex;
    gap: 0.625rem;
    font-weight: 600;
  }
</style>
