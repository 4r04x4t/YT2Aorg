<script>
  import { t } from '../language.svelte.js';
  import FieldError from './FieldError.svelte';
  import Notice from './Notice.svelte';

  /** @typedef {'configured' | 'community' | 'public' | 'test' | 'own'} Choice */
  /**
   * @typedef {object} Props
   * @property {Choice | null} choice
   * @property {string} own the name behind "another collection"
   * @property {string | null} configured the default of the server
   * @property {boolean} several more than one video
   * @property {boolean} [vanishes] the site deletes these videos, so that the test collection keeps nothing of them
   * @property {string | null} error
   */
  /** @type {Props} */
  let { choice = $bindable(), own = $bindable(), configured, several, vanishes = false, error } = $props();
  const id = $props.id();
  const ownWrong = $derived(error !== null && choice === 'own');
  const lost = $derived(
    vanishes && (choice === 'test' || (choice === 'configured' && configured === 'test_collection'))
  );
</script>

{#snippet option(/** @type {Choice} */ value, /** @type {string} */ label, /** @type {string | null} */ help)}
  <label class="choice">
    <input
      type="radio"
      name="collection"
      {value}
      bind:group={choice}
      aria-describedby={help ? `${id}-${value}` : undefined}
    />
    <span>
      <span class="label">{label}</span>
      {#if help}<span class="help muted small" id="{id}-{value}">{help}</span>{/if}
    </span>
  </label>
{/snippet}

<fieldset aria-describedby={error ? `${id}-help ${id}-error` : `${id}-help`}>
  <legend><h2>{t('web.add.collection.title')}</h2></legend>
  <p class="muted" id="{id}-help">{t('web.add.collection.help')}</p>
  <FieldError id="{id}-error" {error} />
  {#if configured}
    {@render option(
      'configured',
      t('web.add.collection.configured', { collection: configured }),
      configured === 'test_collection' ? t('web.add.collection.test_help') : null
    )}
  {/if}
  {#if !several}
    {@render option('community', t('web.add.collection.community'), t('web.add.collection.community_help'))}
  {:else if configured !== 'opensource_movies'}
    {@render option('public', t('web.add.collection.public'), t('web.add.collection.public_help'))}
  {/if}
  {#if configured !== 'test_collection'}
    {@render option('test', t('web.add.collection.test'), t('web.add.collection.test_help'))}
  {/if}
  {@render option('own', t('web.add.collection.own'), t('web.add.collection.own_why'))}
  {#if choice === 'own'}
    <div class="own">
      <label for="{id}-name">{t('web.add.collection.own_label')}</label>
      <p class="muted small" id="{id}-name-help">{t('web.add.collection.own_help')}</p>
      <input
        id="{id}-name"
        type="text"
        name="own_collection"
        autocomplete="off"
        autocapitalize="none"
        spellcheck="false"
        bind:value={own}
        aria-describedby={ownWrong ? `${id}-name-help ${id}-error` : `${id}-name-help`}
        aria-invalid={ownWrong ? 'true' : undefined}
      />
    </div>
  {/if}
  <div aria-live="polite">
    {#if lost}<Notice severity="warning"><p>{t('web.add.collection.vanishes')}</p></Notice>{/if}
  </div>
</fieldset>

<style>
  .label {
    display: block;
    font-weight: 600;
  }

  .help {
    display: block;
  }

  .own {
    display: grid;
    gap: 0.375rem;
    max-inline-size: 30rem;
    margin-inline-start: 2rem;
    margin-block-end: 0.5rem;
  }

  .own label {
    font-weight: 600;
  }
</style>
