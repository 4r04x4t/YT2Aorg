<script>
  import Button from './Button.svelte';

  /**
   * Asks before something ends. The safe answer comes first, so it has the focus; Escape means no.
   * @typedef {object} Props
   * @property {string} title
   * @property {string} text
   * @property {string} yes
   * @property {string} no
   * @property {() => void} onyes
   */
  /** @type {Props} */
  let { title, text, yes, no, onyes } = $props();
  const id = $props.id();
  /** @type {HTMLDialogElement | undefined} */
  let dialog = $state();

  export function open() {
    dialog?.showModal();
  }

  function agree() {
    dialog?.close();
    onyes();
  }
</script>

<dialog bind:this={dialog} aria-labelledby="{id}-title" aria-describedby="{id}-text">
  <h2 id="{id}-title">{title}</h2>
  <p id="{id}-text">{text}</p>
  <div class="row">
    <Button onclick={() => dialog?.close()}>{no}</Button>
    <Button kind="danger" write onclick={agree}>{yes}</Button>
  </div>
</dialog>

<style>
  dialog {
    inline-size: min(30rem, calc(100% - 2rem));
    max-block-size: calc(100% - 2rem);
    padding: 1.5rem;
    border: 1px solid var(--border);
    border-radius: var(--panel-radius);
    background: var(--surface);
    color: var(--text);
  }

  dialog:modal {
    overscroll-behavior: contain;
  }

  dialog::backdrop {
    background: rgb(0 0 0 / 50%);
    overflow: hidden;
    overscroll-behavior: contain;
  }

  p {
    margin-block: 0.75rem 1.25rem;
  }

  .row {
    justify-content: flex-end;
  }

  @media (max-width: 30rem) {
    .row {
      display: grid;
      justify-content: stretch;
    }
  }
</style>
