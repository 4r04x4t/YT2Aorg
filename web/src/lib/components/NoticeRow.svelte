<script>
  import { dateTime, hasText, n, size, t } from '../language.svelte.js';
  import LinkButton from './LinkButton.svelte';
  import Notice from './Notice.svelte';
  import SiteResume from './SiteResume.svelte';

  /** @type {{notice: import('../api/types.js').NoticeData, solved?: () => void}} */
  let { notice, solved } = $props();

  /** Where the next step happens, if this page has a place for it. */
  /** @type {Record<string, [href: string, text: string]>} */
  const places = {
    setup: ['/setup', 'web.banner.setup'],
    part_missing: ['/setup', 'web.notice.part_missing.action'],
    deno: ['/setup', 'web.settings.setup.open'],
    archive_keys: ['/settings/archive-keys', 'web.notice.archive_keys.action'],
    needs_session: ['/jobs?view=attention', 'web.notice.blocked.action'],
    blocked: ['/jobs?view=attention', 'web.notice.blocked.action']
  };
  const known = $derived(hasText(`web.notice.${notice.code}.step`));
  const place = $derived(places[notice.code]);
  const title = $derived(
    ['blocked', 'needs_session'].includes(notice.code)
      ? n(`web.notice.${notice.code}.title`, notice.count ?? 1)
      : t(`web.notice.${notice.code}.title`, notice.params)
  );
  const step = $derived.by(() => {
    const { time, bytes, waiting, name, files } = notice.params;
    return t(`web.notice.${notice.code}.step`, {
      ...(time ? { time: dateTime(String(time)) } : {}),
      ...(bytes ? { free: size(Number(bytes)) } : {}),
      ...(name ? { name, files, waiting: size(Number(waiting)) } : {})
    });
  });
</script>

{#if known}
  <Notice severity={notice.severity} {title} heading>
    <p>{step}</p>
    {#snippet actions()}
      {#if place}<LinkButton href={place[0]}>{t(place[1])}</LinkButton>{/if}
      {#if notice.code === 'site_paused'}
        <SiteResume site={String(notice.params.site)} resumed={solved} />
      {/if}
    {/snippet}
  </Notice>
{/if}
