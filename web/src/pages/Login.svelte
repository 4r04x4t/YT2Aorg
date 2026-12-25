<script module>
  /** A token opens the door exactly once, so it leaves the address before anything else happens. */
  function takeToken() {
    const token = new URLSearchParams(window.location.hash.slice(1)).get('t');
    if (window.location.hash) window.history.replaceState(null, '', '/login');
    return token;
  }
</script>

<script>
  import { tick } from 'svelte';
  import { announcement } from '../lib/announce.svelte.js';
  import { asApiError } from '../lib/api/errors.js';
  import Button from '../lib/components/Button.svelte';
  import CommandBox from '../lib/components/CommandBox.svelte';
  import LanguageChoice from '../lib/components/LanguageChoice.svelte';
  import LinkButton from '../lib/components/LinkButton.svelte';
  import Notice from '../lib/components/Notice.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import ProgressBar from '../lib/components/ProgressBar.svelte';
  import { t } from '../lib/language.svelte.js';
  import { navigate } from '../lib/location.svelte.js';
  import { loadOverview, startConnection } from '../lib/state/server.svelte.js';
  import { api, loadSession, resumeSession, session } from '../lib/state/session.svelte.js';

  /** @typedef {'checking' | 'none' | 'invalid' | 'failed' | 'too_many' | 'offline'} State */

  const farewell = session.farewell;
  /** @type {State} */
  let view = $state('checking');
  let stillIn = $state(false);
  /** Kept in memory only until the server has used it. */
  let token = takeToken();

  async function begin() {
    view = 'checking';
    if (token) return redeem(token);
    const answer = await resumeSession();
    if (answer === 'ok') return enter();
    view = answer === 'offline' ? 'offline' : 'none';
    return undefined;
  }

  /** @param {string} text */
  async function redeem(text) {
    try {
      await api.write('POST', '/login', { token: text });
      token = null;
      await loadSession();
      await enter();
    } catch (cause) {
      const { code } = asApiError(cause);
      if (code === 'offline') view = 'offline';
      else if (code === 'rate_limited') view = 'too_many';
      else if (code === 'internal') view = 'failed';
      else await refuse();
    }
  }

  async function refuse() {
    token = null;
    stillIn = (await resumeSession()) === 'ok';
    view = 'invalid';
  }

  async function enter() {
    startConnection();
    let ready = true;
    try {
      ready = (await loadOverview()).server.ready;
    } catch {
      // The page after this one says what is wrong.
    }
    navigate(session.isAdmin && !ready ? '/setup' : '/', { replace: true });
  }

  /** A new link that is opened in this tab changes only the part behind #, and nothing loads again. */
  function anotherLink() {
    if (!window.location.hash.includes('t=')) return;
    token = takeToken();
    tick().then(begin);
  }

  begin();
</script>

<svelte:window onhashchange={anotherLink} />

<main class="stack wide">
  <p class="name">{t('web.app.title')}</p>
  <PageHead title={t('web.login.title')} />
  {#if view === 'checking'}
    <div class="stack tight">
      <p role="status">{t('web.login.checking')}</p>
      <ProgressBar label={t('web.login.checking')} />
    </div>
  {:else}
    {#if view === 'invalid'}
      <Notice severity="error" title={t('web.login.invalid.title')} focus>
        <p>{t('web.login.invalid.step')}</p>
        <p>{t('web.login.invalid.stolen')}</p>
        {#snippet actions()}
          {#if stillIn}<LinkButton href="/">{t('web.missing.step')}</LinkButton>{/if}
        {/snippet}
      </Notice>
    {:else if view === 'failed'}
      <Notice severity="error" title={t('web.login.failed.title')} focus>
        <p>{t('web.login.failed.step')}</p>
        {#snippet actions()}<Button onclick={begin}>{t('web.common.try_again')}</Button>{/snippet}
      </Notice>
    {:else if view === 'too_many'}
      <Notice severity="warning" focus>
        <p>{t('web.login.too_many')}</p>
        {#snippet actions()}<Button onclick={begin}>{t('web.common.try_again')}</Button>{/snippet}
      </Notice>
    {:else if view === 'offline'}
      <Notice severity="error" title={t('web.conn.offline.title')} focus>
        <p>{t('web.error.offline')}</p>
        {#snippet actions()}<Button onclick={begin}>{t('web.common.try_again')}</Button>{/snippet}
      </Notice>
    {:else if farewell}
      <Notice severity="info"><p>{t(`web.login.${farewell}`)}</p></Notice>
    {/if}
    <section class="stack">
      <h2>{t('web.login.how.title')}</h2>
      <ol class="stack">
        <li>
          <div class="stack tight">
            <p>{t('web.login.how.terminal')}</p>
            <CommandBox command="yt2aorg web login" />
            <p class="muted small">{t('web.login.how.service')}</p>
          </div>
        </li>
        <li>{t('web.login.how.open')}</li>
      </ol>
      <p class="muted">{t('web.login.how.telegram')}</p>
    </section>
  {/if}
  <LanguageChoice />
  <div class="visually-hidden" role="status">{announcement.text}</div>
</main>

<style>
  main {
    max-inline-size: 40rem;
    margin-inline: auto;
    padding: 2rem 1rem 3rem;
  }

  .name {
    font-weight: 700;
    color: var(--muted);
  }

  ol {
    padding-inline-start: 1.5rem;
    justify-items: stretch;
  }

  li::marker {
    font-weight: 650;
    color: var(--accent);
  }

  @media (min-width: 700px) {
    main {
      padding-block-start: 5rem;
    }
  }
</style>
