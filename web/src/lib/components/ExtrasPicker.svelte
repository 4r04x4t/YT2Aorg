<script>
  import { t } from '../language.svelte.js';
  import Field from './Field.svelte';

  /** @typedef {import('../api/types.js').CommentMode} CommentMode */
  /** @typedef {import('../api/types.js').ChatMode} ChatMode */

  /**
   * What is archived next to the videos: comments and chat.
   * @typedef {object} Props
   * @property {CommentMode | ''} comments
   * @property {ChatMode | ''} chat
   * @property {{top: number, all: number}} limits the most comments per video
   * @property {number | null} [count] of the comments that the page announces
   * @property {boolean} [recording] a recording gets no comments
   * @property {boolean} [emotes] the pictures of the chat are emotes
   * @property {'site' | 'video' | null} [noComments] why there are none
   * @property {'site' | 'video' | null} [noChat]
   * @property {import('../api/types.js').DefaultExtras | null} [server] when the choice may follow the server
   */
  /** @type {Props} */
  let {
    comments = $bindable(),
    chat = $bindable(),
    limits,
    count = null,
    recording = false,
    emotes = false,
    noComments = null,
    noChat = null,
    server = null
  } = $props();

  const help = $derived.by(() => {
    const mode = comments || server?.comments;
    if (mode !== 'top' && mode !== 'all') return undefined;
    const limit = limits[mode];
    return count === null
      ? t('web.add.extras.comments_help', { limit })
      : t('web.add.extras.comments_help_count', { limit, count });
  });

  /** @type {CommentMode[]} */
  const commentModes = ['off', 'top', 'all'];
  /** @type {ChatMode[]} */
  const chatModes = ['off', 'messages', 'messages+avatars'];
  /** @param {CommentMode} mode */
  const commentText = (mode) => t(`web.add.extras.comments.${mode}`);
  /** @param {ChatMode} mode */
  const chatText = (mode) =>
    t(`web.add.extras.chat.${mode === 'messages+avatars' ? (emotes ? 'emotes' : 'avatars') : mode}`);
</script>

<fieldset aria-describedby="extras-help">
  <legend><h2>{t('web.add.extras.title')}</h2></legend>
  <p class="muted" id="extras-help">{t('web.add.extras.help')}</p>
  <div class="stack">
    {#if noComments}
      <p>{t(`web.add.extras.no_comments.${noComments}`)}</p>
    {:else if !recording}
      <Field name="comments" label={t('web.add.extras.comments')} {help}>
        {#snippet children(ties)}
          <select {...ties} bind:value={comments}>
            {#if server}
              <option value="">{t('web.add.extras.server', { now: commentText(server.comments) })}</option>
            {/if}
            {#each commentModes as mode (mode)}
              <option value={mode}>{commentText(mode)}</option>
            {/each}
          </select>
        {/snippet}
      </Field>
    {/if}
    {#if noChat}
      <p>{t(`web.add.extras.no_chat.${noChat}`)}</p>
    {:else}
      <Field name="chat" label={t('web.add.extras.chat')}>
        {#snippet children(ties)}
          <select {...ties} bind:value={chat}>
            {#if server}
              <option value="">{t('web.add.extras.server', { now: chatText(server.chat) })}</option>
            {/if}
            {#each chatModes as mode (mode)}
              <option value={mode}>{chatText(mode)}</option>
            {/each}
          </select>
        {/snippet}
      </Field>
    {/if}
  </div>
</fieldset>

<style>
  .stack {
    margin-block-start: 0.75rem;
  }

  select {
    max-inline-size: 28rem;
  }
</style>
