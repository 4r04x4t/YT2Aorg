<script>
  import LoadError from './lib/components/LoadError.svelte';
  import Shell from './lib/components/Shell.svelte';
  import { ApiError } from './lib/api/errors.js';
  import { language } from './lib/language.svelte.js';
  import { here, navigate, startRouter } from './lib/location.svelte.js';
  import { loadOverview, startConnection, status } from './lib/state/server.svelte.js';
  import { resumeSession, session } from './lib/state/session.svelte.js';
  import Add from './pages/Add.svelte';
  import Channel from './pages/Channel.svelte';
  import ChannelNew from './pages/ChannelNew.svelte';
  import Channels from './pages/Channels.svelte';
  import Job from './pages/Job.svelte';
  import Jobs from './pages/Jobs.svelte';
  import Keys from './pages/Keys.svelte';
  import Login from './pages/Login.svelte';
  import Missing from './pages/Missing.svelte';
  import Overview from './pages/Overview.svelte';
  import Routes from './pages/Routes.svelte';
  import Settings from './pages/Settings.svelte';
  import Setup from './pages/Setup.svelte';

  /** @type {Record<string, import('svelte').Component<any, any, any>>} */
  const pages = {
    overview: Overview,
    setup: Setup,
    add: Add,
    jobs: Jobs,
    job: Job,
    channels: Channels,
    channel: Channel,
    channel_new: ChannelNew,
    settings: Settings,
    keys: Keys,
    routes: Routes
  };
  const route = $derived(here.route);
  /** @type {import('svelte').Component<any, any, any>} */
  const Page = $derived(pages[route.name] ?? Missing);
  let silent = $state(false);

  $effect(() => startRouter());
  $effect(() => {
    document.documentElement.lang = language.current;
  });

  /** An open page of an earlier visit goes on; the login page looks after itself. */
  async function resume() {
    silent = false;
    const answer = await resumeSession();
    if (answer === 'offline') silent = true;
    else if (answer === 'none') navigate('/login', { replace: true });
    else startConnection();
  }

  if (here.route.name !== 'login') resume();

  // Every page shows the state of the queue, so it is kept fresh outside of the pages.
  $effect(() => {
    if (!session.data) return undefined;
    void status.round;
    const refresh = () => loadOverview().catch(() => {});
    refresh();
    const timer = setInterval(
      () => {
        if (!document.hidden && !status.offline) refresh();
      },
      status.mode === 'polling' ? 5000 : 30_000
    );
    return () => clearInterval(timer);
  });
</script>

{#if route.name === 'login'}
  <Login />
{:else if session.data}
  <Shell>
    {#key here.path}<Page {...route.params} />{/key}
  </Shell>
{:else if silent}
  <main class="alone"><LoadError error={new ApiError('offline')} retry={resume} /></main>
{/if}

<style>
  .alone {
    max-inline-size: 40rem;
    margin: 2rem auto;
    padding-inline: 1rem;
  }
</style>
