<script>
  import { errorText } from '../api/errors.js';
  import { hasText, t } from '../language.svelte.js';
  import Button from './Button.svelte';
  import Notice from './Notice.svelte';

  /** @type {{error: import('../api/errors.js').ApiError, retry: () => void}} */
  let { error, retry } = $props();
  // Reading changes nothing, so the text about an uncertain result would only confuse here.
  const text = $derived(
    error.code === 'offline'
      ? t('web.conn.offline.title')
      : t(errorText(error.code, hasText), /** @type {any} */ (error.params))
  );
</script>

<Notice severity="error" title={t('web.common.load_failed')}>
  <p>{text}</p>
  {#snippet actions()}<Button onclick={retry}>{t('web.common.try_again')}</Button>{/snippet}
</Notice>
