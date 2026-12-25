<script>
  import { botCheckGuide } from '../docs.js';
  import { dateTime, hasText, language, n, t } from '../language.svelte.js';
  import { session } from '../state/session.svelte.js';
  import CommandBox from './CommandBox.svelte';
  import OuterLink from './OuterLink.svelte';

  /** Links that the server did not accept, each with the reason. */
  /** @type {{refused: import('../api/types.js').RefusedLink[], more: number}} */
  let { refused, more } = $props();

  /** @param {import('../api/types.js').RefusedLink} entry */
  function reason({ code, params }) {
    const name = code === 'entries_limit' && params.archived ? 'entries_limit_archived' : code;
    const key = `web.refused.${name}`;
    const time = typeof params.until === 'string' ? dateTime(params.until) : '';
    return hasText(key) ? t(key, { ...params, time }) : t('web.refused.failed');
  }
</script>

{#if refused.length}
  <section class="stack tight">
    <h2>{n('web.add.refused', refused.length + more)}</h2>
    <ul class="lines" role="list">
      {#each refused as entry, index (index)}
        <li>
          <p class="link foreign" dir="auto">{entry.link}</p>
          <p class="muted">{reason(entry)}</p>
          {#if entry.command}
            <p class="muted">{t('web.refused.command')}</p>
            <CommandBox command={entry.command} />
          {/if}
        </li>
      {/each}
    </ul>
    {#if more}<p class="muted">{n('web.common.and_more', more)}</p>{/if}
    {#if refused.some(({ code }) => ['age', 'bot_check', 'site_paused'].includes(code))}
      {#if session.isAdmin}
        <p><OuterLink href={botCheckGuide(language.current)}>{t('web.site.help')}</OuterLink></p>
      {:else}<p>{t('web.problem.login.bot')}</p>{/if}
    {/if}
  </section>
{/if}

<style>
  li {
    padding-block: 0.625rem;
  }

  .link {
    font-weight: 600;
  }
</style>
