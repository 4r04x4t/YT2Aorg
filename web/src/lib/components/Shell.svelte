<script>
  import { announcement } from '../announce.svelte.js';
  import { t } from '../language.svelte.js';
  import { here } from '../location.svelte.js';
  import { status } from '../state/server.svelte.js';
  import { logOut } from '../state/session.svelte.js';
  import Button from './Button.svelte';
  import ConnectionBanner from './ConnectionBanner.svelte';
  import Icon from './Icon.svelte';
  import QueueBanner from './QueueBanner.svelte';

  /** @type {{children: import('svelte').Snippet}} */
  let { children } = $props();

  const entries = [
    { name: 'overview', href: '/', pages: ['overview', 'setup'] },
    { name: 'add', href: '/add', pages: ['add'] },
    { name: 'jobs', href: '/jobs', pages: ['jobs', 'job'] },
    { name: 'channels', href: '/channels', pages: ['channels', 'channel', 'channel_new'] },
    { name: 'settings', href: '/settings', pages: ['settings', 'keys'] }
  ];
  let leaving = $state(false);

  /** @param {{href: string, pages: string[]}} entry @returns {'page' | 'true' | undefined} */
  function currentOf({ href, pages }) {
    if (here.path === href) return 'page';
    return pages.includes(here.route.name) ? 'true' : undefined;
  }

  async function leave() {
    leaving = true;
    try {
      await logOut('/session');
    } catch {
      // The banner says that the server does not answer; the button is there again.
    }
    leaving = false;
  }
</script>

<a class="skip" href="#content">{t('web.nav.skip')}</a>
<div class="frame">
  <header>
    <p class="name">{t('web.app.title')}</p>
    <nav aria-label={t('web.nav.label')}>
      <ul role="list">
        {#each entries as entry (entry.name)}
          <li>
            <a href={entry.href} aria-current={currentOf(entry)}>
              <Icon name={entry.name} /><span>{t(`web.nav.${entry.name}`)}</span>
            </a>
          </li>
        {/each}
      </ul>
    </nav>
    <div class="leave">
      <Button kind="quiet" icon="logout" write busy={leaving} onclick={leave}>{t('web.nav.logout')}</Button>
    </div>
  </header>
  <main id="content" tabindex="-1">
    <div class="banners"><ConnectionBanner /><QueueBanner /></div>
    <div class="page" class:stale={status.offline}>{@render children()}</div>
    {#if status.mode === 'polling'}
      <p class="connection muted small">{t('web.conn.polling')}</p>
    {:else if status.mode === 'live'}
      <p class="connection muted small">{t('web.conn.live')}</p>
    {/if}
  </main>
</div>
<div class="visually-hidden" role="status">{announcement.text}</div>

<style>
  .skip {
    position: fixed;
    z-index: 3;
    inset-block-start: 0.5rem;
    inset-inline-start: 0.5rem;
    padding: 0.75rem 1rem;
    border-radius: var(--control-radius);
    background: var(--accent);
    color: var(--on-accent);
    font-weight: 600;
  }

  .skip:not(:focus) {
    translate: 0 -200%;
  }

  .name,
  .leave {
    display: none;
  }

  nav {
    position: fixed;
    z-index: 2;
    inset: auto 0 0;
    padding: 0 env(safe-area-inset-right, 0px) env(safe-area-inset-bottom, 0px) env(safe-area-inset-left, 0px);
    border-block-start: 1px solid var(--line);
    background: var(--surface);
  }

  ul {
    display: flex;
    justify-content: center;
  }

  li {
    flex: 1 1 0;
    min-inline-size: 0;
    max-inline-size: 8rem;
  }

  li a {
    position: relative;
    display: grid;
    justify-items: center;
    align-content: center;
    gap: 0.125rem;
    min-block-size: var(--bar);
    padding: 0.375rem 0.125rem;
    color: var(--muted);
    font-size: clamp(0.625rem, 3vw, 0.75rem);
    font-weight: 600;
    line-height: 1.2;
    text-align: center;
    text-decoration: none;
  }

  li a span {
    max-inline-size: 100%;
    overflow-wrap: anywhere;
  }

  li a:hover {
    color: var(--text);
  }

  li a:focus-visible {
    outline-offset: -3px;
  }

  li a[aria-current] {
    color: var(--accent);
  }

  li a[aria-current]::before {
    content: '';
    position: absolute;
    inset-block-start: -1px;
    inset-inline: 25%;
    block-size: 3px;
    border-radius: 0 0 3px 3px;
    background: var(--accent);
  }

  main {
    display: grid;
    align-content: start;
    grid-template-columns: minmax(0, 1fr);
    gap: 1.5rem;
    max-inline-size: 60rem;
    padding: 1.25rem max(1rem, env(safe-area-inset-right, 0px))
      calc(var(--bar) + 2rem + env(safe-area-inset-bottom, 0px)) max(1rem, env(safe-area-inset-left, 0px));
  }

  .page {
    display: grid;
    align-content: start;
    grid-template-columns: minmax(0, 1fr);
    gap: 1.5rem;
  }

  /* Colour stands for "now"; what may be out of date has none. */
  .stale {
    filter: grayscale(1);
  }

  main:focus {
    outline: none;
  }

  .banners {
    display: grid;
    gap: 0.75rem;
  }

  .banners:not(:has(*)) {
    display: none;
  }

  .connection {
    margin-block-start: 0.5rem;
  }

  @media (min-width: 700px) {
    .frame {
      display: grid;
      grid-template-columns: 14rem minmax(0, 1fr);
      max-inline-size: 78rem;
      margin-inline: auto;
    }

    header {
      position: sticky;
      inset-block-start: 0;
      display: flex;
      flex-direction: column;
      align-items: stretch;
      gap: 1.5rem;
      block-size: 100vh;
      block-size: 100dvh;
      padding: 1.75rem 0.75rem 1rem;
      overflow-y: auto;
    }

    .name {
      display: block;
      padding-inline: 0.75rem;
      font-size: var(--lead);
      font-weight: 700;
      letter-spacing: -0.01em;
    }

    .leave {
      display: block;
      margin-block-start: auto;
    }

    nav {
      position: static;
      padding: 0;
      border: 0;
      background: none;
    }

    ul {
      display: grid;
      justify-content: stretch;
      gap: 0.25rem;
    }

    li {
      max-inline-size: none;
    }

    li a {
      display: flex;
      align-items: center;
      justify-content: flex-start;
      gap: 0.75rem;
      min-block-size: var(--target);
      padding: 0.5rem 0.75rem;
      border-radius: var(--control-radius);
      font-size: var(--body);
      text-align: start;
    }

    li a:hover {
      background: var(--line);
    }

    li a[aria-current] {
      background: var(--accent-tint);
    }

    li a[aria-current]::before {
      display: none;
    }

    main,
    .page {
      gap: 1.75rem;
    }

    main {
      padding: 1.75rem 2rem 3rem;
    }
  }

  /* A low window, such as a phone on its side: the bar must not cover the page. */
  @media (max-width: 699px) and (max-height: 26rem) {
    nav {
      position: static;
      border-block-start: 0;
      border-block-end: 1px solid var(--line);
    }
  }
</style>
