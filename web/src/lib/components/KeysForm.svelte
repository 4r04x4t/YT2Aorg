<script>
  import { onDestroy } from 'svelte';
  import { asApiError, errorText } from '../api/errors.js';
  import { focusFirstError } from '../focus.js';
  import { checkKeys } from '../keys.js';
  import { hasText, t } from '../language.svelte.js';
  import { api } from '../state/session.svelte.js';
  import Button from './Button.svelte';
  import CommandBox from './CommandBox.svelte';
  import Field from './Field.svelte';
  import Icon from './Icon.svelte';
  import Notice from './Notice.svelte';
  import OuterLink from './OuterLink.svelte';
  import ProgressBar from './ProgressBar.svelte';
  import Rich from './Rich.svelte';

  /** archive.org may take half a minute, and a running check of a job half a minute more. */
  const limit = 95_000;

  /**
   * @typedef {object} Props
   * @property {string | null} path where the keys are stored on the server
   * @property {(state: import('../api/types.js').KeysState) => void} done
   * @property {() => void} environment the keys turned out to come from the environment
   */
  /** @type {Props} */
  let { path, done, environment } = $props();
  let access = $state('');
  let secret = $state('');
  let visible = $state(false);
  let saving = $state(false);
  /** @type {{access_key?: string, secret_key?: string}} */
  let errors = $state({});
  /** @type {import('../api/errors.js').ApiError | null} */
  let failure = $state.raw(null);
  /** @type {HTMLFormElement | undefined} */
  let form = $state();

  // The keys live only as long as this form.
  onDestroy(() => {
    access = '';
    secret = '';
  });

  /** @param {SubmitEvent} event */
  async function save(event) {
    event.preventDefault();
    if (saving) return;
    failure = null;
    errors = checkKeys(access.trim(), secret.trim());
    if (Object.keys(errors).length) return focusFirstError(form);
    saving = true;
    try {
      const body = { access_key: access.trim(), secret_key: secret.trim() };
      const answer = await api.write('PUT', '/settings/archive-keys', body, { limit });
      access = '';
      secret = '';
      done(answer);
    } catch (cause) {
      refuse(asApiError(cause));
    }
    saving = false;
    return undefined;
  }

  /** @param {import('../api/errors.js').ApiError} error */
  function refuse(error) {
    secret = '';
    if (error.code === 'keys_environment') return environment();
    if (error.field === 'access_key' || error.field === 'secret_key') {
      errors = { [error.field]: errorText(error.code, hasText) };
      return focusFirstError(form);
    }
    failure = error;
    return undefined;
  }

  const plain = /** @type {const} */ ({
    autocomplete: 'off',
    autocapitalize: 'none',
    autocorrect: 'off',
    spellcheck: false
  });
</script>

<ol class="stack steps">
  <li>
    <p>{t('web.keys.step_login')}</p>
    <OuterLink href="https://archive.org/account/login">archive.org/account/login</OuterLink>
  </li>
  <li>
    <p>{t('web.keys.step_page')}</p>
    <OuterLink href="https://archive.org/account/s3.php">archive.org/account/s3.php</OuterLink>
  </li>
  <li><p>{t('web.keys.step_copy')}</p></li>
</ol>

<form class="panel padded stack" novalidate autocomplete="off" onsubmit={save} bind:this={form}>
  {#if failure}
    <Notice severity="error" focus>
      {#if failure.code === 'keys_not_saved' && failure.params.path}
        <p>
          <Rich key="web.keys.error.not_saved" name="path" value={String(failure.params.path)} />
        </p>
        <CommandBox command={String(failure.params.command)} />
      {:else}
        <p>{t(errorText(failure.code, hasText), failure.params)}</p>
      {/if}
    </Notice>
  {/if}
  <Field
    name="access_key"
    label={t('web.keys.access.label')}
    error={errors.access_key ? t(errors.access_key) : null}
  >
    {#snippet children(ties)}
      <input {...ties} {...plain} type="text" class="mono" readonly={saving} bind:value={access} />
    {/snippet}
  </Field>
  <Field
    name="secret_key"
    label={t('web.keys.secret.label')}
    error={errors.secret_key ? t(errors.secret_key) : null}
  >
    {#snippet children(ties)}
      <span class="secret">
        <input
          {...ties}
          {...plain}
          type={visible ? 'text' : 'password'}
          class="mono"
          readonly={saving}
          bind:value={secret}
        />
        <button
          type="button"
          aria-label={t(visible ? 'web.keys.secret.hide' : 'web.keys.secret.show')}
          onclick={() => (visible = !visible)}
        >
          <Icon name={visible ? 'hide' : 'show'} />
        </button>
      </span>
    {/snippet}
  </Field>
  {#if path}<p class="muted small"><Rich key="web.keys.privacy" name="path" value={path} /></p>{/if}
  <Button type="submit" kind="main" write busy={saving}>{t('web.keys.save')}</Button>
  <div role="status" class="stack tight">
    {#if saving}
      <p>{t('web.keys.saving')}</p>
      <ProgressBar label={t('web.keys.saving')} />
    {/if}
  </div>
</form>

<style>
  .steps {
    max-inline-size: 42rem;
    padding-inline-start: 1.5rem;
    gap: 0.75rem;
  }

  li {
    padding-inline-start: 0.25rem;
  }

  li::marker {
    font-weight: 650;
    color: var(--accent);
  }

  form {
    gap: 1.25rem;
    max-inline-size: 42rem;
  }

  [role='status']:not(:has(*)) {
    display: none;
  }

  .secret {
    position: relative;
    display: block;
  }

  .secret input {
    padding-inline-end: 3.25rem;
  }

  .secret button {
    position: absolute;
    inset-block: 0;
    inset-inline-end: 0;
    display: grid;
    place-items: center;
    inline-size: var(--target);
    border: 0;
    border-radius: var(--control-radius);
    background: none;
    color: var(--muted);
    cursor: pointer;
  }

  .secret button:focus-visible {
    outline-offset: -3px;
  }
</style>
