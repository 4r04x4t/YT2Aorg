<script>
  import { asApiError, errorText } from '../lib/api/errors.js';
  import Button from '../lib/components/Button.svelte';
  import ConfigView from '../lib/components/ConfigView.svelte';
  import LanguageChoice from '../lib/components/LanguageChoice.svelte';
  import LinkButton from '../lib/components/LinkButton.svelte';
  import Notice from '../lib/components/Notice.svelte';
  import OuterLink from '../lib/components/OuterLink.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import { dateTime, hasText, n, t } from '../lib/language.svelte.js';
  import { keepFresh } from '../lib/state/resource.svelte.js';
  import { api, loadSession, logOut, session } from '../lib/state/session.svelte.js';

  /** @type {'/session' | '/sessions' | null} */
  let leaving = $state(null);
  let failure = $state('');
  const info = $derived(session.data);
  // The number of logged-in browsers may have changed since the page was opened.
  keepFresh(() => loadSession());
  /** @type {ReturnType<typeof keepFresh<import('../lib/api/types.js').KeysState>> | null} */
  const keys = session.isAdmin ? keepFresh((signal) => api.get('/settings/archive-keys', { signal })) : null;

  /** @param {'/session' | '/sessions'} which */
  async function leave(which) {
    leaving = which;
    failure = '';
    try {
      await logOut(which);
    } catch (cause) {
      const { code, params } = asApiError(cause);
      const lasting = which === '/sessions' && code === 'internal';
      failure = lasting ? t('web.settings.sessions.failed') : t(errorText(code, hasText), params);
    }
    leaving = null;
  }
</script>

<PageHead title={t('web.settings.title')} />

<section class="panel padded"><LanguageChoice heading /></section>

{#if session.isAdmin}
  <section class="panel padded split">
    <div class="stack tight">
      <h2>{t('web.settings.keys.title')}</h2>
      {#if keys?.data}
        <p>
          {t(
            keys.data.source === 'environment' ? 'web.keys.environment' : `web.keys.state.${keys.data.state}`
          )}
        </p>
      {/if}
    </div>
    <LinkButton href="/settings/archive-keys">{t('web.settings.keys.open')}</LinkButton>
  </section>
  <section class="panel padded split">
    <h2>{t('web.settings.setup.title')}</h2>
    <LinkButton href="/setup">{t('web.settings.setup.open')}</LinkButton>
  </section>
  <section class="panel padded split">
    <h2>{t('web.settings.routes.title')}</h2>
    <LinkButton href="/settings/routes">{t('web.settings.routes.open')}</LinkButton>
  </section>
{/if}

{#if info}
  <section class="panel padded stack">
    <div class="stack tight">
      <h2>{t('web.settings.sessions.title')}</h2>
      <p>{n('web.settings.sessions.count', info.sessions)}</p>
      <p class="muted">{t('web.settings.sessions.until', { time: dateTime(info.expires_at) })}</p>
    </div>
    {#if failure}<Notice severity="error" focus><p>{failure}</p></Notice>{/if}
    <div class="row">
      <Button
        write
        busy={leaving === '/session'}
        disabled={leaving !== null}
        onclick={() => leave('/session')}
      >
        {t('web.nav.logout')}
      </Button>
      <Button
        write
        busy={leaving === '/sessions'}
        disabled={leaving !== null}
        describedby="everywhere"
        onclick={() => leave('/sessions')}
      >
        {t('web.settings.sessions.logout_all')}
      </Button>
    </div>
    <p class="muted small" id="everywhere">{t('web.settings.sessions.logout_all_text')}</p>
  </section>
{/if}

{#if session.isAdmin}<ConfigView />{/if}

<section class="stack tight">
  <h2>{t('web.settings.about.title')}</h2>
  <p>{t('web.app.title')} {info?.version}</p>
  <p class="muted">{t('web.settings.about.license')}</p>
  <p class="row links">
    <OuterLink href="https://github.com/4r04x4t/YT2Aorg">{t('web.settings.about.source')}</OuterLink>
    <OuterLink href={new URL('/licenses.txt', window.location.origin).href}>
      {t('web.settings.about.notices')}
    </OuterLink>
  </p>
</section>

<style>
  .split {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 1rem 2rem;
  }

  .split > :global(:first-child) {
    flex: 1 1 14rem;
  }

  .links {
    gap: 0.25rem 1.5rem;
  }

  .links :global(a) {
    padding-block: 0.625rem;
  }
</style>
