<script>
  import { languages } from '../i18n.js';
  import { chooseLanguage, language, t } from '../language.svelte.js';
  import { sendLanguage } from '../state/session.svelte.js';

  /** Each language is written in itself, so that it can be found by those who need it. */
  /** @type {{heading?: boolean}} */
  let { heading = false } = $props();

  /** @param {import('../i18n.js').Language} next */
  async function choose(next) {
    await chooseLanguage(next);
    sendLanguage().catch(() => {});
  }
</script>

<fieldset>
  <legend>
    {#if heading}<h2>{t('web.settings.language.title')}</h2>{:else}{t('web.settings.language.title')}{/if}
  </legend>
  <div class="row">
    {#each languages as name (name)}
      <label class="choice">
        <input
          type="radio"
          name="language"
          checked={language.current === name}
          onchange={() => choose(name)}
        />
        <span lang={name}>{t(`web.settings.language.${name}`)}</span>
      </label>
    {/each}
  </div>
</fieldset>

<style>
  legend {
    font-weight: 600;
  }

  .row {
    gap: 0 1.5rem;
  }

  .choice {
    padding-inline-end: 0.5rem;
  }
</style>
