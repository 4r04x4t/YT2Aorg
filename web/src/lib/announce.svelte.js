let text = $state('');
/** @type {ReturnType<typeof setTimeout> | undefined} */
let timer;

/** The one live region of the page; Shell shows it to screen readers. */
export const announcement = {
  get text() {
    return text;
  }
};

/**
 * Tells a screen reader what happened, once the browser has finished moving the focus.
 * @param {string} message
 */
export function announce(message) {
  clearTimeout(timer);
  text = '';
  timer = setTimeout(() => (text = message), 150);
}
