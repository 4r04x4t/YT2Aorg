<script>
  import Icon from './Icon.svelte';

  /** The error of a group of choices. */
  /** @type {{id: string, error: string | null}} */
  let { id, error } = $props();
</script>

{#if error}<p {id}><Icon name="error" /><span>{error}</span></p>{/if}

<style>
  p {
    display: flex;
    gap: 0.375rem;
    color: var(--danger);
    font-weight: 600;
  }
</style>
