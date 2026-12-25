<script>
  import { errorText } from '../api/errors.js';
  import { readLinkFile } from '../linkfile.js';
  import { focusFirstError } from '../focus.js';
  import { hasText, t } from '../language.svelte.js';
  import { adding, check } from '../state/add.svelte.js';
  import { session } from '../state/session.svelte.js';
  import Button from './Button.svelte';
  import Field from './Field.svelte';
  import LinkButton from './LinkButton.svelte';
  import LookUpNotice from './LookUpNotice.svelte';
  import Notice from './Notice.svelte';
  import RefusedLinks from './RefusedLinks.svelte';

  const limits = $derived(session.data?.limits);
  const preview = $derived(adding.preview);
  const error = $derived(adding.error);
  const inField = $derived(error && ['links_empty', 'too_large'].includes(error.code));
  const text = $derived(error ? t(errorText(error.code, hasText), /** @type {any} */ (error.params)) : null);
  let missing = $state(false);
  let fileProblem = $state('');
  /** @type {HTMLFormElement | undefined} */
  let form = $state();

  /** @param {SubmitEvent} event */
  async function submit(event) {
    event.preventDefault();
    missing = !adding.text.trim();
    if (!missing) await check();
    focusFirstError(form);
  }

  /** @param {Event & {currentTarget: HTMLInputElement}} event */
  async function read(event) {
    const input = event.currentTarget;
    const file = input.files?.[0];
    if (!file) return;
    const answer = await readLinkFile(file, limits?.list_bytes ?? 1_048_576);
    fileProblem = answer.problem ?? '';
    if (answer.text !== undefined) {
      adding.text = [adding.text.trim(), answer.text].filter(Boolean).join('\n');
      missing = false;
    }
    input.value = '';
  }
</script>

{#if error?.code !== 'not_ready'}<LookUpNotice />{/if}
{#if preview?.state === 'empty'}
  <section class="stack">
    <Notice severity="warning" title={t('web.add.preview.none')} focus />
    <RefusedLinks refused={preview.refused} more={preview.refused_more} />
  </section>
{/if}

<form class="panel padded stack" novalidate onsubmit={submit} bind:this={form}>
  {#if text && !inField}
    <Notice severity={error?.code === 'preview_expired' ? 'warning' : 'error'} focus>
      <p>{text}</p>
      {#snippet actions()}
        {#if error?.code === 'not_ready' && session.isAdmin}
          <LinkButton href="/setup">{t('web.banner.setup')}</LinkButton>
        {/if}
      {/snippet}
    </Notice>
  {/if}
  <Field
    name="links"
    label={t('web.add.links.label')}
    help={t('web.add.links.help', { links: limits?.links ?? 50 })}
    error={missing ? t('web.add.empty') : inField ? text : null}
  >
    {#snippet children(ties)}
      <textarea
        {...ties}
        rows="6"
        dir="ltr"
        spellcheck="false"
        autocapitalize="none"
        autocomplete="off"
        inputmode="url"
        readonly={adding.busy}
        bind:value={adding.text}
        oninput={() => (missing = false)}></textarea>
    {/snippet}
  </Field>
  <p class="muted small">
    {t('web.add.links.channel_hint')} <a href="/channels">{t('web.nav.channels')}</a>
  </p>
  <Field name="file" label={t('web.add.file.label')} error={fileProblem ? t(fileProblem) : null}>
    {#snippet children(ties)}
      <input {...ties} type="file" accept=".txt,text/plain" onchange={read} />
    {/snippet}
  </Field>
  <Button type="submit" kind="main" write busy={adding.busy}>{t('web.add.check')}</Button>
</form>

<style>
  form {
    gap: 1.25rem;
  }

  textarea {
    font-family: ui-monospace, 'Cascadia Mono', 'SF Mono', Menlo, Consolas, 'Liberation Mono', monospace;
    font-size: 0.9375rem;
    max-block-size: 24rem;
    field-sizing: content;
    min-block-size: 9.5rem;
    overflow-wrap: anywhere;
  }

  input[type='file'] {
    max-inline-size: 100%;
    min-block-size: var(--target);
    padding-block: 0.25rem;
  }

  input[type='file']::file-selector-button {
    min-block-size: 2.25rem;
    margin-inline-end: 0.75rem;
    padding: 0.25rem 1rem;
    border: 1px solid var(--border);
    border-radius: var(--control-radius);
    background: var(--surface);
    color: var(--text);
    font: inherit;
    font-weight: 600;
    cursor: pointer;
  }
</style>
