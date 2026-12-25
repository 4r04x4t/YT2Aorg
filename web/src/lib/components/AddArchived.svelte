<script>
  import { n, t } from '../language.svelte.js';
  import { startAgain } from '../state/add.svelte.js';
  import Button from './Button.svelte';
  import Notice from './Notice.svelte';
  import PreviewVideos from './PreviewVideos.svelte';
  import RefusedLinks from './RefusedLinks.svelte';

  /** Everything behind the links is on archive.org already, so there is nothing to confirm. */
  /** @type {{preview: import('../api/types.js').Preview}} */
  let { preview } = $props();
</script>

<section class="stack">
  <Notice severity="good" title={n('web.add.archived.title', preview.video_count)}>
    <p>{t('web.add.archived.step')}</p>
  </Notice>
  <PreviewVideos videos={preview.videos} more={preview.videos_more} />
  <RefusedLinks refused={preview.refused} more={preview.refused_more} />
  <div class="row">
    <Button kind="main" onclick={startAgain}>{t('web.add.result.again')}</Button>
  </div>
</section>
