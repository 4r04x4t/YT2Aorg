import { mount } from 'svelte';
import App from './App.svelte';
import './app.css';
import { startLanguage } from './lib/language.svelte.js';

const target = document.getElementById('app');
if (await startLanguage()) {
  if (target) mount(App, { target });
} else {
  // The connection broke off between two files, so there is no text to choose from.
  target?.append(
    'YT2Aorg could not be loaded. Reload the page. / Az oldal nem töltődött be. Töltse be újra.'
  );
}
