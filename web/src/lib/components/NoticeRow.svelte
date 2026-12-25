<script>
  import { dateTime, hasText, n, size, t } from '../language.svelte.js';
  import { stepFor, whileWaiting } from '../problem.js';
  import { session } from '../state/session.svelte.js';
  import LinkButton from './LinkButton.svelte';
  import Notice from './Notice.svelte';
  import SiteResume from './SiteResume.svelte';

  /** @type {{notice: import('../api/types.js').NoticeData, solved?: () => void}} */
  let { notice, solved } = $props();

  /** @param {string} key */
  const stepOf = (key) => stepFor(key, session.isAdmin);

  /** Where the next step happens, if this page has a place for it. */
  /** @type {Record<string, [href: string, text: string]>} */
  const places = {
    setup: ['/setup', 'web.banner.setup'],
    part_missing: ['/setup', 'web.notice.part_missing.action'],
    deno: ['/setup', 'web.settings.setup.open'],
    archive_keys: ['/settings/archive-keys', 'web.notice.archive_keys.action'],
    archive_spam: ['/jobs?view=attention', 'web.notice.blocked.action'],
    waiting: ['/jobs', 'web.notice.blocked.action'],
    needs_session: ['/jobs?view=attention', 'web.notice.blocked.action'],
    blocked: ['/jobs?view=attention', 'web.notice.blocked.action']
  };
  const counts = $derived(['blocked', 'needs_session', 'waiting'].includes(notice.code));
  /** The jobs themselves name the others. */
  const mostShown = 3;
  /** Why the jobs stand still, and what helps: the notices of an administrator and of a user differ. */
  const reasons = $derived(
    (Array.isArray(notice.params.reasons) ? notice.params.reasons : [])
      .filter((key) => hasText(`web.problem.${key}.reason`))
      .slice(0, mostShown)
  );
  const known = $derived(hasText(`web.notice.${notice.code}.step`) || reasons.length > 0);
  const place = $derived(places[notice.code]);
  /** @type {Record<string, string | number>} */
  const plain = $derived(
    Object.fromEntries(
      Object.entries(notice.params).flatMap(([name, value]) => (Array.isArray(value) ? [] : [[name, value]]))
    )
  );
  const title = $derived(
    counts
      ? n(`web.notice.${notice.code}.title`, notice.count ?? 1)
      : t(`web.notice.${notice.code}.title`, plain)
  );
  const step = $derived.by(() => {
    const { time, bytes, waiting, name, files } = notice.params;
    if (notice.code === 'waiting') return t('web.notice.waiting.next', { time: dateTime(String(time)) });
    return t(`web.notice.${notice.code}.step`, {
      ...(time ? { time: dateTime(String(time)) } : {}),
      ...(bytes ? { free: size(Number(bytes)) } : {}),
      ...(name ? { name: String(name), files: Number(files), waiting: size(Number(waiting)) } : {})
    });
  });
</script>

{#if known}
  <Notice severity={notice.severity} {title} heading>
    {#each reasons as key (key)}
      <p>
        {t(`web.problem.${key}.reason`)}
        {t(notice.code === 'waiting' ? whileWaiting(key, session.isAdmin, hasText) : stepOf(key))}
      </p>
    {/each}
    <p>{step}</p>
    {#if notice.code === 'blocked'}<p>{t('web.notice.blocked.next')}</p>{/if}
    {#snippet actions()}
      {#if place}<LinkButton href={place[0]}>{t(place[1])}</LinkButton>{/if}
      {#if notice.code === 'site_paused'}
        <SiteResume site={String(notice.params.site)} resumed={solved} />
      {/if}
    {/snippet}
  </Notice>
{/if}
