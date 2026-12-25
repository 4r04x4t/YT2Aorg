/** The form of a key, as the server checks it: no blanks and no line breaks. */
const form = /^[A-Za-z0-9._~+/=-]{8,128}$/;

/**
 * @param {string} access
 * @param {string} secret
 * @returns {{access_key?: string, secret_key?: string}} keys of the texts for wrong fields
 */
export function checkKeys(access, secret) {
  /** @type {{access_key?: string, secret_key?: string}} */
  const errors = {};
  if (!access) errors.access_key = 'web.keys.error.required';
  else if (!form.test(access)) errors.access_key = 'web.keys.error.format';
  if (!secret) errors.secret_key = 'web.keys.error.required';
  else if (!form.test(secret)) errors.secret_key = 'web.keys.error.format';
  return errors;
}
