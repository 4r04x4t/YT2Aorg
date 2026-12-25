<script>
  import JobListView from '../lib/components/JobListView.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import { t } from '../lib/language.svelte.js';
  import { changeQuery, here } from '../lib/location.svelte.js';
  import { address } from '../lib/router.js';
  import { status } from '../lib/state/server.svelte.js';

  const views = ['queue', 'attention', 'history'];
  const results = ['done', 'failed', 'skipped', 'cancelled'];
  const typingPause = 400;

  const view = $derived(views.find((name) => name === here.query.get('view')) ?? 'queue');
  const q = $derived(here.query.get('q') ?? '');
  const result = $derived(
    view === 'history' ? (results.find((name) => name === here.query.get('state')) ?? '') : ''
  );
  const filter = $derived({ view, state: result, q });
  /** Changes by itself when the address changes, and by hand while somebody types. */
  let typed = $derived(q);
  const counts = $derived(status.overview?.counts);
  const stopped = $derived(counts ? counts.blocked + counts.failed + counts.needs_session : 0);

  /** @type {ReturnType<typeof setTimeout> | undefined} */
  let timer;

  function search() {
    clearTimeout(timer);
    changeQuery({ q: typed.trim() || null });
  }

  /** @param {SubmitEvent} event */
  function submit(event) {
    event.preventDefault();
    search();
  }

  function later() {
    clearTimeout(timer);
    timer = setTimeout(search, typingPause);
  }
</script>

<PageHead title={t('web.jobs.title')} />

<div class="stack">
  <nav aria-label={t('web.jobs.title')}>
    <ul role="list">
      {#each views as name (name)}
        <li>
          <a href={address('/jobs', { view: name, q })} aria-current={view === name ? 'page' : undefined}>
            <span>
              {t(`web.jobs.tab.${name}`)}
              {#if name === 'attention' && stopped}<span class="count numbers">{stopped}</span>{/if}
            </span>
          </a>
        </li>
      {/each}
    </ul>
  </nav>
  <search>
    <form onsubmit={submit}>
      <label class="search">
        <span>{t('web.jobs.search.label')}</span>
        <input
          type="search"
          name="q"
          maxlength="200"
          autocomplete="off"
          autocapitalize="none"
          spellcheck="false"
          enterkeyhint="search"
          bind:value={typed}
          oninput={later}
        />
      </label>
      {#if view === 'history'}
        <label>
          <span>{t('web.jobs.state.label')}</span>
          <select
            name="state"
            value={result}
            onchange={(event) => changeQuery({ state: event.currentTarget.value || null })}
          >
            <option value="">{t('web.jobs.state.all')}</option>
            {#each results as name (name)}<option value={name}>{t(`web.state.${name}`)}</option>{/each}
          </select>
        </label>
      {/if}
    </form>
  </search>
  {#key JSON.stringify(filter)}
    <JobListView {filter} clear={() => changeQuery({ q: null })} />
  {/key}
</div>

<style>
  nav ul {
    display: grid;
    grid-template-columns: repeat(3, minmax(min-content, 1fr));
    border-block-end: 1px solid var(--line);
  }

  nav a {
    display: grid;
    place-content: center;
    block-size: 100%;
    min-block-size: var(--target);
    padding: 0.5rem 0.25rem;
    border-block-end: 3px solid transparent;
    color: var(--muted);
    font-size: 0.9375rem;
    font-weight: 600;
    line-height: 1.3;
    text-align: center;
    text-decoration: none;
  }

  @media (min-width: 700px) {
    nav ul {
      display: flex;
      gap: 1.75rem;
    }

    nav a {
      padding-inline: 0;
      font-size: var(--body);
    }
  }

  nav a:hover {
    color: var(--text);
    border-color: var(--border);
  }

  nav a[aria-current] {
    border-color: var(--accent);
    color: var(--accent);
  }

  .count {
    display: inline-block;
    min-inline-size: 1.5rem;
    margin-inline-start: 0.125rem;
    padding: 0 0.4375rem;
    border-radius: 1rem;
    background: var(--danger-tint);
    color: var(--danger);
    font-size: var(--small);
    text-align: center;
  }

  form {
    display: flex;
    flex-wrap: wrap;
    gap: 0.75rem 1rem;
  }

  label {
    display: grid;
    gap: 0.375rem;
    flex: 1 1 11rem;
    font-weight: 600;
  }

  label :is(input, select) {
    font-weight: 400;
  }

  .search {
    flex: 3 1 18rem;
  }
</style>
