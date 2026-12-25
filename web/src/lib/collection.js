/**
 * What stands behind archive.org/details/, also when somebody pasted the whole address.
 * @param {string} text
 */
export function collectionName(text) {
  return text
    .trim()
    .replace(/^(https?:\/\/)?(www\.)?archive\.org\/details\//i, '')
    .replace(/[/?#].*$/, '');
}

/** @param {string} name */
export const validCollection = (name) => /^[A-Za-z0-9._-]+$/.test(name);

/**
 * @param {'configured' | 'community' | 'public' | 'test' | 'own' | null} choice
 * @param {string} own
 * @param {string | null} configured
 * @returns {{collection: string | null, problem: string | null}} problem: key of a text
 */
export function chosenCollection(choice, own, configured) {
  if (choice === null) return { collection: null, problem: 'web.add.collection.required' };
  if (choice === 'community') return { collection: null, problem: null };
  if (choice === 'public') return { collection: 'opensource_movies', problem: null };
  if (choice === 'test') return { collection: 'test_collection', problem: null };
  if (choice === 'configured') return { collection: configured, problem: null };
  const collection = collectionName(own);
  return { collection, problem: validCollection(collection) ? null : 'web.add.collection.invalid' };
}
