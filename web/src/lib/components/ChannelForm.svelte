<script>
  import { untrack } from 'svelte';
  import { errorText } from '../api/errors.js';
  import {
    changesOf,
    draftOf,
    fittingSections,
    intervals,
    onTwitch,
    problemsOf,
    rebase,
    sectionsOf,
    settingsOf
  } from '../channelform.js';
  import { focusFirstError } from '../focus.js';
  import { hasText, span, t } from '../language.svelte.js';
  import { session } from '../state/session.svelte.js';
  import Button from './Button.svelte';
  import ExtrasPicker from './ExtrasPicker.svelte';
  import Field from './Field.svelte';
  import FieldError from './FieldError.svelte';
  import Notice from './Notice.svelte';

  /** @typedef {import('../api/errors.js').ApiError} ApiError */
  /** @typedef {import('../api/types.js').ChannelSettings & {url: string}} Settings */

  /**
   * @typedef {object} Props
   * @property {Settings} [settings] of a channel that is watched already
   * @property {boolean} busy
   * @property {ApiError | null} error of the last attempt
   * @property {boolean} [blocked] the server cannot look channels up yet
   * @property {(settings: Settings, changes: Partial<Settings>) => Promise<void>} send all settings, and those that the user changed
   */
  /** @type {Props} */
  let { settings, busy, error, blocked = false, send } = $props();
  const id = $props.id();
  // svelte-ignore state_referenced_locally
  const isNew = settings === undefined;
  // svelte-ignore state_referenced_locally
  const draft = $state(draftOf(settings, session.data?.default_collection));
  /** What the form shows without the changes of the user. */
  // svelte-ignore state_referenced_locally
  let shown = $state.raw(draftOf(settings, session.data?.default_collection));
  let more = $state(false);
  /** @type {Record<string, string>} */
  let problems = $state({});
  /** @type {HTMLFormElement | undefined} */
  let form = $state();
  const zone = $derived(session.data?.time_zone ?? 'UTC');
  const defaults = $derived(session.data?.default_extras ?? null);
  const twitch = $derived(onTwitch(draft.url));
  /** The page of a channel warns of the collection that it has already. */
  const vanishes = $derived(
    twitch && draft.collection.trim() === 'test_collection' && settings?.collection !== 'test_collection'
  );
  /** An interval that was set on the command line may have no text of its own. */
  const special = $derived(
    intervals.some(([, seconds]) => String(seconds) === shown.rhythm) || shown.rhythm === 'cron'
      ? null
      : Number(shown.rhythm)
  );

  /** @param {string} name @returns {string | null} */
  function errorOf(name) {
    const local = problems[name];
    if (local) return t(local);
    if (error?.field !== name) return null;
    if (error.code === 'collection_required') return t('web.form.error.collection');
    return t(errorText(error.code, hasText), /** @type {any} */ (error.params));
  }

  /** @param {SubmitEvent} event */
  async function submit(event) {
    event.preventDefault();
    if (busy) return;
    problems = problemsOf(draft, isNew);
    if (!Object.keys(problems).length) {
      const wanted = settingsOf(draft);
      await send(wanted, changesOf(settingsOf(shown), wanted));
    }
    focusFirstError(form);
  }

  // Somebody else may change the channel while this form is open.
  $effect(() => {
    if (!settings) return;
    const now = draftOf(settings);
    untrack(() => {
      rebase(draft, shown, now);
      shown = now;
    });
  });

  // A lookup ends long after the form was sent; its error leads to the field all the same.
  $effect(() => {
    if (error?.field && !busy) untrack(() => focusFirstError(form));
  });

  const plain = /** @type {const} */ ({ autocomplete: 'off', autocapitalize: 'none', spellcheck: false });
</script>

<form class="stack" novalidate onsubmit={submit} oninput={() => (problems = {})} bind:this={form}>
  <fieldset class="all stack" disabled={busy}>
    {#if isNew}
      <Field
        name="url"
        label={t('web.form.link.label')}
        help={t('web.form.link.help')}
        error={errorOf('url')}
      >
        {#snippet children(ties)}
          <input
            {...ties}
            {...plain}
            type="url"
            dir="ltr"
            bind:value={draft.url}
            oninput={() => (draft.sections = fittingSections(draft.url, draft.sections))}
          />
        {/snippet}
      </Field>
    {/if}
    <Field
      name="collection"
      label={t('web.form.collection.label')}
      help={t('web.form.collection.help')}
      error={errorOf('collection')}
    >
      {#snippet children(ties)}
        <input {...ties} {...plain} type="text" dir="ltr" bind:value={draft.collection} />
      {/snippet}
    </Field>
    {#if vanishes}
      <Notice severity="warning"><p>{t('web.add.collection.vanishes')}</p></Notice>
    {/if}

    <fieldset
      aria-describedby={errorOf('sections') ? `${id}-sections ${id}-sections-error` : `${id}-sections`}
      data-invalid={errorOf('sections') ? '' : undefined}
    >
      <legend>{t('web.form.sections.label')}</legend>
      <p class="muted small" id="{id}-sections">{t('web.form.sections.help')}</p>
      <FieldError id="{id}-sections-error" error={errorOf('sections')} />
      <div class="sections">
        {#each sectionsOf(draft.url) as name (name)}
          <label class="choice">
            <input type="checkbox" name="sections" value={name} bind:group={draft.sections} />
            <span>{t(`web.form.section.${name}`)}</span>
          </label>
        {/each}
      </div>
    </fieldset>

    {#if defaults}
      <ExtrasPicker
        bind:comments={draft.comments}
        bind:chat={draft.chat}
        limits={defaults.comment_limits}
        emotes={twitch}
        noComments={twitch ? 'site' : null}
        server={defaults}
      />
    {/if}

    <label class="choice">
      <input
        type="checkbox"
        name="backfill"
        bind:checked={draft.backfill}
        onchange={() => (more ||= draft.backfill)}
        aria-describedby="{id}-backfill"
      />
      <span>
        <strong>{t('web.form.backfill.label')}</strong>
        <span class="block muted small" id="{id}-backfill">{t('web.form.backfill.help')}</span>
      </span>
    </label>

    <details bind:open={more}>
      <summary>{t('web.form.more')}</summary>
      <div class="stack more">
        <label class="choice">
          <input type="checkbox" name="auto" bind:checked={draft.auto} />
          <span><strong>{t('web.form.auto.label')}</strong></span>
        </label>
        <Field
          name="interval_seconds"
          label={t('web.form.interval.label')}
          error={errorOf('interval_seconds')}
        >
          {#snippet children(ties)}
            <select {...ties} bind:value={draft.rhythm}>
              {#if special}<option value={String(special)}>{span(special)}</option>{/if}
              {#each intervals as [name, seconds] (name)}
                <option value={String(seconds)}>{t(`web.form.interval.${name}`)}</option>
              {/each}
              <option value="cron">{t('web.form.interval.cron')}</option>
            </select>
          {/snippet}
        </Field>
        {#if draft.rhythm === 'cron'}
          <Field
            name="cron"
            label={t('web.form.cron.label')}
            help={t('web.form.cron.help', { zone })}
            error={errorOf('cron')}
          >
            {#snippet children(ties)}
              <input {...ties} {...plain} type="text" class="mono" dir="ltr" bind:value={draft.cron} />
            {/snippet}
          </Field>
        {/if}
        <fieldset aria-describedby={errorOf('quiet_from') ? `${id}-quiet ${id}-quiet-error` : `${id}-quiet`}>
          <legend>{t('web.form.quiet.label')}</legend>
          <p class="muted small" id="{id}-quiet">{t('web.form.quiet.help', { zone })}</p>
          <FieldError id="{id}-quiet-error" error={errorOf('quiet_from')} />
          <div class="row times">
            <label>
              <span>{t('web.form.quiet.from')}</span>
              <input
                type="time"
                name="quiet_from"
                bind:value={draft.from}
                aria-invalid={errorOf('quiet_from') ? 'true' : undefined}
              />
            </label>
            <label>
              <span>{t('web.form.quiet.to')}</span>
              <input type="time" name="quiet_to" bind:value={draft.to} />
            </label>
          </div>
        </fieldset>
        <Field
          name="delay_seconds"
          label={t('web.form.delay.label')}
          help={t('web.form.delay.help')}
          error={errorOf('delay_seconds')}
        >
          {#snippet children(ties)}
            <input {...ties} type="text" inputmode="decimal" autocomplete="off" bind:value={draft.delay} />
          {/snippet}
        </Field>
        <Field
          name="daily_videos"
          label={t('web.form.daily_videos.label')}
          help={t('web.form.daily_videos.help')}
          error={errorOf('daily_videos')}
        >
          {#snippet children(ties)}
            <input {...ties} type="text" inputmode="numeric" autocomplete="off" bind:value={draft.videos} />
          {/snippet}
        </Field>
        <Field
          name="daily_bytes"
          label={t('web.form.daily_data.label')}
          help={t('web.form.daily_data.help')}
          error={errorOf('daily_bytes')}
        >
          {#snippet children(ties)}
            <input {...ties} type="text" inputmode="decimal" autocomplete="off" bind:value={draft.data} />
          {/snippet}
        </Field>
      </div>
    </details>
  </fieldset>
  <Button
    type="submit"
    kind="main"
    write
    {busy}
    busyText={isNew ? undefined : t('web.common.saving')}
    disabled={blocked}
  >
    {t(isNew ? 'web.form.submit' : 'web.common.save')}
  </Button>
</form>

<style>
  form {
    max-inline-size: 42rem;
    gap: 1.25rem;
  }

  .all {
    gap: 1.25rem;
  }

  legend {
    font-weight: 600;
    margin-block-end: 0.375rem;
  }

  strong {
    font-weight: 600;
  }

  .block {
    display: block;
  }

  .sections {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(min(11rem, 100%), 1fr));
    gap: 0 1rem;
  }

  details {
    border-block: 1px solid var(--line);
  }

  .more {
    gap: 1.25rem;
    padding-block: 0.5rem 1.25rem;
  }

  .times {
    margin-block-start: 0.375rem;
  }

  .times label {
    display: grid;
    gap: 0.25rem;
    flex: 1 1 8rem;
    max-inline-size: 12rem;
  }

  select,
  input[inputmode] {
    max-inline-size: 24rem;
  }
</style>
