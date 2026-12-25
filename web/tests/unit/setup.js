import { languages, loadLanguage } from '../../src/lib/i18n.js';

// The page loads the language of its reader; the tests need all of them.
await Promise.all(languages.map(loadLanguage));
