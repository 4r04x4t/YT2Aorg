<script>
  import { onDestroy } from 'svelte';
  import { asApiError, errorText } from '../lib/api/errors.js';
  import Button from '../lib/components/Button.svelte';
  import EmptyState from '../lib/components/EmptyState.svelte';
  import Facts from '../lib/components/Facts.svelte';
  import LoadError from '../lib/components/LoadError.svelte';
  import Notice from '../lib/components/Notice.svelte';
  import OuterLink from '../lib/components/OuterLink.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import Skeleton from '../lib/components/Skeleton.svelte';
  import { configDocs } from '../lib/docs.js';
  import { dateTime, hasText, size, t } from '../lib/language.svelte.js';
  import { keepFresh } from '../lib/state/resource.svelte.js';
  import { onEvent } from '../lib/state/server.svelte.js';
  import { api } from '../lib/state/session.svelte.js';

  /** @typedef {import('../lib/api/types.js').SiteRoutes} SiteRoutes */
  /** @typedef {import('../lib/api/types.js').SiteRoute} SiteRoute */
  /** @typedef {import('../lib/api/types.js').SiteRouteTest} SiteRouteTest */

  /** The ways to the video sites. They are set up in config.yaml; here they are tested and switched. */
  /** @type {ReturnType<typeof keepFresh<SiteRoutes>>} */
  const routes = keepFresh((signal) => api.get('/routes', { signal }));
  onDestroy(onEvent('server', () => routes.reload()));

  /** A test asks two services through a route that may be slow. */
  const limit = 85_000;
  /** The route and the button that is at work. */
  let busy = $state('');
  let failure = $state('');
  /** @type {Record<string, SiteRouteTest>} */
  const results = $state({});
  const list = $derived(routes.data?.routes ?? []);
  const allOff = $derived(list.length > 0 && list.every(({ state }) => state === 'off'));
  const direct = $derived(list.some(({ kind }) => kind === 'direct'));

  /**
   * @param {SiteRoute} route
   * @param {'test' | 'on' | 'off'} what
   */
  async function act({ name }, what) {
    busy = `${name} ${what}`;
    failure = '';
    try {
      const answer = await api.write('POST', `/routes/${encodeURIComponent(name)}/${what}`, undefined, {
        limit
      });
      if (what === 'test') results[name] = answer;
      else routes.set(answer);
      if (what === 'test') routes.reload();
    } catch (cause) {
      const { code, params } = asApiError(cause);
      failure = t(errorText(code, hasText), params);
    }
    busy = '';
  }

  /** @param {SiteRouteTest} result */
  function verdict(result) {
    return result.ok
      ? t('web.routes.test.ok', { time: result.answer_ms })
      : t('web.routes.test.failed', { problem: t(`web.routes.problem.${result.problem}`) });
  }
</script>

<PageHead title={t('web.routes.title')}><p class="prose">{t('web.routes.intro')}</p></PageHead>

{#if failure}<Notice severity="error" focus><p>{failure}</p></Notice>{/if}
{#if allOff}<Notice severity="warning"><p>{t('web.routes.all_off')}</p></Notice>{/if}

{#if routes.data}
  {#if list.length === 0}
    <EmptyState title={t('web.routes.none')}><p>{t('web.routes.none_text')}</p></EmptyState>
  {:else}
    <ol class="stack">
      {#each list as route, at (route.name)}
        {@const result = results[route.name]}
        <li class="panel padded stack">
          <div class="stack tight">
            <h2>{at + 1}. {route.name}</h2>
            <p class="muted">
              {t(`web.routes.kind.${route.kind}`)}
              {#if route.via}<code dir="ltr">{route.via}</code>{/if}
            </p>
          </div>
          <p>
            <strong>{t(`web.routes.state.${route.state}`)}</strong>
            {#if route.problem && route.state !== 'off'}<span>
                {t(`web.routes.problem.${route.problem}`)}
                {#if route.line}{t('web.routes.file_line', { line: route.line })}{/if}
              </span>{/if}
          </p>
          {#if route.ignored.length > 0}
            <p class="muted">{t('web.routes.ignored', { settings: route.ignored.join(', ') })}</p>
          {/if}
          {#each route.rests as rest (rest.site)}
            <p>{t('web.routes.rests', { site: rest.site, time: dateTime(rest.until) })}</p>
          {/each}
          <div aria-live="polite">
            {#if result}
              <Notice severity={result.ok ? 'good' : 'error'}><p>{verdict(result)}</p></Notice>
              {#if result.ok}
                <Facts>
                  <div>
                    <dt>{t('web.routes.test.address')}</dt>
                    <dd><code dir="ltr">{result.address ?? t('web.common.none')}</code></dd>
                  </div>
                  {#if result.direct_address}
                    <div>
                      <dt>{t('web.routes.test.direct')}</dt>
                      <dd><code dir="ltr">{result.direct_address}</code></dd>
                    </div>
                  {/if}
                  {#if result.bytes_per_second}
                    <div>
                      <dt>{t('web.routes.test.speed')}</dt>
                      <dd>{t('web.routes.test.per_second', { size: size(result.bytes_per_second) })}</dd>
                    </div>
                  {/if}
                </Facts>
              {/if}
            {/if}
          </div>
          <div class="row">
            <Button
              write
              busy={busy === `${route.name} test`}
              disabled={busy !== ''}
              onclick={() => act(route, 'test')}
            >
              {t('web.routes.test.button', { name: route.name })}
            </Button>
            {#if route.state === 'off'}
              <Button
                write
                busy={busy === `${route.name} on`}
                disabled={busy !== ''}
                onclick={() => act(route, 'on')}
              >
                {t('web.routes.on', { name: route.name })}
              </Button>
            {:else}
              <Button
                write
                busy={busy === `${route.name} off`}
                disabled={busy !== ''}
                onclick={() => act(route, 'off')}
              >
                {t('web.routes.off', { name: route.name })}
              </Button>
            {/if}
          </div>
        </li>
      {/each}
    </ol>
    <p class="prose">{t(direct ? 'web.routes.direct_listed' : 'web.routes.no_direct')}</p>
    <p class="muted prose">{t('web.routes.test.help')}</p>
  {/if}
  <p><OuterLink href={`${configDocs}#routes`}>{t('web.routes.docs')}</OuterLink></p>
{:else if routes.error}
  <LoadError error={routes.error} retry={routes.reload} />
{:else}
  <Skeleton rows={3} />
{/if}

<style>
  ol {
    padding: 0;
    list-style: none;
  }
</style>
