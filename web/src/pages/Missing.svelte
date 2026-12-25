<script>
  import LinkButton from '../lib/components/LinkButton.svelte';
  import PageHead from '../lib/components/PageHead.svelte';
  import { t } from '../lib/language.svelte.js';
</script>

<PageHead title={t('web.missing.title')} />
<div class="row"><LinkButton kind="main" href="/">{t('web.missing.step')}</LinkButton></div>
