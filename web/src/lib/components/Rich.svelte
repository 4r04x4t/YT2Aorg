<script>
  import { around } from '../language.svelte.js';

  /**
   * A text with one value that stands out, such as a path.
   * @type {{key: string, name: string, value: string, params?: import('../i18n.js').TextParams}}
   */
  let { key, name, value, params } = $props();
  const [before, after] = $derived(around(key, name, params));
</script>

{before}<code dir="ltr">{value}</code>{after}
