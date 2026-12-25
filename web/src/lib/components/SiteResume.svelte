<script>
  import { announce } from '../announce.svelte.js';
  import { asApiError, errorText } from '../api/errors.js';
  import { botCheckGuide } from '../docs.js';
  import { hasText, language, t } from '../language.svelte.js';
  import { api } from '../state/session.svelte.js';
  import Button from './Button.svelte';
  import OuterLink from './OuterLink.svelte';

  /** Ends the pause that follows a bot check, and leads to what helps when it comes back. */
  /** @type {{site: string, resumed?: () => void}} */
  let { site, resumed } = $props();
  let busy = $state(false);
  let failure = $state('');

  async function resume() {
    busy = true;
    failure = '';
    try {
      await api.write('POST', '/sites/resume', { site });
      announce(t('web.site.resumed', { site }));
      resumed?.();
    } catch (cause) {
      const { code, params } = asApiError(cause);
      failure = t(errorText(code, hasText), params);
      announce(failure);
    }
    busy = false;
  }
</script>

<Button write {busy} onclick={resume}>{t('web.site.resume')}</Button>
<OuterLink href={botCheckGuide(language.current)}>{t('web.site.help')}</OuterLink>
{#if failure}<p>{failure}</p>{/if}
