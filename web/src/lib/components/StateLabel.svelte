<script module>
  /** @type {Record<string, [icon: string, tone: string]>} */
  const looks = {
    'web.state.queued': ['waiting', 'muted'],
    'web.state.leased': ['check', 'accent'],
    'web.state.downloading': ['download', 'accent'],
    'web.state.recording': ['record', 'accent'],
    'web.state.uploading': ['upload', 'accent'],
    'web.state.verifying': ['verify', 'accent'],
    'web.state.done': ['good', 'good'],
    'web.state.failed': ['error', 'danger'],
    'web.state.blocked': ['error', 'danger'],
    'web.state.needs_session': ['waiting', 'warning'],
    'web.state.skipped': ['skipped', 'muted'],
    'web.state.cancelled': ['cancelled', 'muted'],
    'web.channels.state.automatic': ['good', 'good'],
    'web.channels.state.paused': ['paused', 'warning'],
    'web.channels.state.manual': ['paused', 'muted'],
    'web.setup.state.ready': ['good', 'good'],
    'web.setup.state.missing': ['error', 'danger'],
    'web.setup.state.rejected': ['error', 'danger'],
    'web.setup.state.recommended': ['info', 'muted'],
    'web.setup.state.low': ['error', 'danger'],
    'web.overview.queue.running': ['good', 'good'],
    'web.overview.queue.paused': ['paused', 'danger'],
    'web.overview.queue.held': ['paused', 'danger']
  };
</script>

<script>
  import { t } from '../language.svelte.js';
  import Icon from './Icon.svelte';

  /** A state is always a symbol and a word, never only a colour. */
  /** @type {{text: string}} text: key of the text */
  let { text } = $props();
  const [icon, tone] = $derived(looks[text] ?? ['info', 'muted']);
</script>

<span class="state {tone}"><Icon name={icon} />{t(text)}</span>

<style>
  .state {
    display: inline-flex;
    align-items: center;
    gap: 0.375rem;
    font-weight: 600;
    color: var(--muted);
  }

  .state > :global(svg) {
    inline-size: 1.25rem;
    block-size: 1.25rem;
  }

  .accent {
    color: var(--accent);
  }

  .good {
    color: var(--good);
  }

  .warning {
    color: var(--warning);
  }

  .danger {
    color: var(--danger);
  }
</style>
