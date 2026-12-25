import svelte from 'eslint-plugin-svelte';

/** Rules for all code. Unknown names are found by svelte-check, which reads the types. */
const rules = {
  'array-callback-return': 'error',
  complexity: ['error', 15],
  curly: ['error', 'multi-line'],
  eqeqeq: ['error', 'always', { null: 'ignore' }],
  'max-lines': ['error', { max: 500, skipBlankLines: true, skipComments: true }],
  'max-lines-per-function': ['error', { max: 80, skipBlankLines: true, skipComments: true }],
  'no-constant-condition': 'error',
  'no-dupe-keys': 'error',
  'no-empty': 'error',
  'no-eval': 'error',
  'no-implied-eval': 'error',
  'no-new-func': 'error',
  'no-param-reassign': 'error',
  'no-promise-executor-return': 'error',
  'no-restricted-properties': [
    'error',
    { property: 'innerHTML', message: 'Text from other sites must never become HTML.' },
    { property: 'outerHTML', message: 'Text from other sites must never become HTML.' },
    { property: 'insertAdjacentHTML', message: 'Text from other sites must never become HTML.' },
    { object: 'document', property: 'write', message: 'Text from other sites must never become HTML.' },
    { object: 'document', property: 'cookie', message: 'The login cookie is HttpOnly; keep nothing else.' }
  ],
  'no-self-compare': 'error',
  'no-shadow': 'error',
  'no-unreachable': 'error',
  'no-unused-vars': ['error', { argsIgnorePattern: '^_', varsIgnorePattern: '^_' }],
  'no-use-before-define': ['error', { functions: false, classes: false, variables: false }],
  'no-var': 'error',
  'object-shorthand': 'error',
  'prefer-const': 'error'
};

/** What the page may not use: storage for anything but the language, and windows of other pages. */
const page = {
  'no-console': 'error',
  'no-restricted-globals': [
    'error',
    { name: 'sessionStorage', message: 'The page keeps nothing but the language.' },
    { name: 'localStorage', message: 'Only language.svelte.js may use it, for the language.' }
  ]
};

export default [
  { ignores: ['node_modules/', 'test-results/', 'playwright-report/', 'dist/'] },
  { linterOptions: { reportUnusedDisableDirectives: 'error' } },
  ...svelte.configs['flat/recommended'],
  ...svelte.configs['flat/prettier'],
  { files: ['**/*.js'], rules },
  { files: ['src/**/*.js'], rules: page },
  {
    files: ['**/*.svelte', '**/*.svelte.js'],
    rules: {
      ...rules,
      ...page,
      // Svelte assigns to props and state by design.
      'no-param-reassign': 'off',
      'prefer-const': 'off',
      'svelte/prefer-const': ['error', { destructuring: 'all', excludedRunes: ['$props', '$derived'] }],
      'svelte/button-has-type': 'error',
      'svelte/no-at-html-tags': 'error',
      // The policy of the server blocks style="…". A style:name directive sets one value and is fine.
      'no-restricted-syntax': [
        'error',
        { selector: 'SvelteAttribute[key.name="style"]', message: 'Use a class or a style:name directive.' }
      ],
      // Maps and sets of listeners and of pages that were left are not shown, so nothing has to react.
      'svelte/prefer-svelte-reactivity': 'off',
      'svelte/no-target-blank': 'error',
      // The router listens to clicks on plain links; there is no SvelteKit here.
      'svelte/no-navigation-without-resolve': 'off'
    }
  },
  {
    files: ['src/lib/language.svelte.js'],
    rules: { 'no-restricted-globals': 'off' }
  },
  {
    files: ['tests/**/*.js', 'fake/**/*.js', 'scripts/**/*.js'],
    // Tests try on purpose what the page must not do.
    rules: { 'max-lines-per-function': 'off', 'no-restricted-properties': 'off' }
  }
];
