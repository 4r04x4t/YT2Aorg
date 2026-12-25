<script>
  import Icon from './Icon.svelte';

  /**
   * Label, help and error of one input. The snippet gets the attributes that tie them together.
   * @typedef {{id: string, name: string, 'aria-describedby': string | undefined, 'aria-invalid': 'true' | undefined}} Ties
   * @typedef {object} Props
   * @property {string} name also marks the field for the focus after an error
   * @property {string} label
   * @property {string} [help]
   * @property {string | null} [error]
   * @property {import('svelte').Snippet<[Ties]>} children
   */
  /** @type {Props} */
  let { name, label, help, error = null, children } = $props();
  const id = $props.id();
  const described = $derived(
    [help ? `${id}-help` : '', error ? `${id}-error` : ''].filter(Boolean).join(' ') || undefined
  );
</script>

<div class="field">
  <label for={id}>{label}</label>
  {#if help}<p class="muted small" id="{id}-help">{help}</p>{/if}
  {@render children({ id, name, 'aria-describedby': described, 'aria-invalid': error ? 'true' : undefined })}
  {#if error}<p class="error" id="{id}-error"><Icon name="error" /><span>{error}</span></p>{/if}
</div>

<style>
  .field {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 0.375rem;
    inline-size: 100%;
  }

  label {
    font-weight: 600;
  }

  .error {
    display: flex;
    gap: 0.375rem;
    color: var(--danger);
    font-weight: 600;
  }
</style>
