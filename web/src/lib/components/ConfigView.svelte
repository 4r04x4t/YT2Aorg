<script>
  import { configDocs } from '../docs.js';
  import { t, hasText } from '../language.svelte.js';
  import { keepFresh } from '../state/resource.svelte.js';
  import { api } from '../state/session.svelte.js';
  import CommandBox from './CommandBox.svelte';
  import Facts from './Facts.svelte';
  import LoadError from './LoadError.svelte';
  import OuterLink from './OuterLink.svelte';
  import Skeleton from './Skeleton.svelte';

  const example = 'data_cap:\n  limit: 100GB';
  /** The settings of config.yaml as the server uses them. They have the names of the file. */
  /** @type {ReturnType<typeof keepFresh<import('../api/types.js').Settings>>} */
  const settings = keepFresh((signal) => api.get('/settings', { signal }), { every: 120_000 });
</script>

<section class="stack">
  <h2>{t('web.settings.config.title')}</h2>
  {#if settings.data}
    {@const { config_file: file, edit_command: edit, restart_command: restart, groups } = settings.data}
    <div class="stack">
      <p class="prose">{t('web.settings.config.help')}</p>
      <CommandBox command={file} />
      {#if edit}
        <p class="prose">
          {t(settings.data.config_exists ? 'web.settings.config.open' : 'web.settings.config.create')}
        </p>
        <CommandBox command={edit} />
        {#if edit.includes('nano ')}<p class="muted">{t('web.settings.config.nano')}</p>{/if}
      {/if}
      <p class="prose">{t('web.settings.config.example')}</p>
      <CommandBox command={example} />
      {#if restart}
        <p class="prose">{t('web.settings.config.restart')}</p>
        <CommandBox command={restart} />
      {:else}
        <p class="prose">{t('web.settings.config.restart_hand')}</p>
      {/if}
      <p><OuterLink href={configDocs}>{t('web.settings.config.docs')}</OuterLink></p>
    </div>
    {#each groups as group (group.id)}
      <details class="group">
        <summary>
          {hasText(`web.settings.group.${group.id}`) ? t(`web.settings.group.${group.id}`) : group.id}
        </summary>
        <Facts long>
          {#each group.items as item (item.key)}
            <div>
              <dt class="mono" dir="ltr">{item.key}</dt>
              <dd class:muted={item.hidden || item.value === null}>
                {#if item.hidden}{t('web.settings.hidden')}
                {:else if item.value === null}{t('web.common.none')}
                {:else}<code dir="ltr">{item.value}</code>{/if}
              </dd>
            </div>
          {/each}
        </Facts>
      </details>
    {/each}
  {:else if settings.error}
    <LoadError error={settings.error} retry={settings.reload} />
  {:else}
    <Skeleton rows={4} />
  {/if}
</section>

<style>
  .group[open] {
    margin-block-end: 0.5rem;
  }
</style>
