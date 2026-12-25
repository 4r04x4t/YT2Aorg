import { tick } from 'svelte';

/**
 * Leads to the first field that has to be corrected, also when it is in a closed part of the form.
 * @param {HTMLElement | undefined} form
 */
export async function focusFirstError(form) {
  await tick();
  const field = form?.querySelector('[aria-invalid="true"], [data-invalid] input:not(:disabled)');
  if (!(field instanceof HTMLElement)) return;
  const closed = field.closest('details');
  if (closed) closed.open = true;
  field.focus();
}
