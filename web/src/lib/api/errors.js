/** An answer of the server that says no, or no answer at all. */
export class ApiError extends Error {
  /**
   * @param {string} code as in section "Errors" of the API, or offline, or left
   * @param {{status?: number, field?: string | null, params?: Record<string, string | number>}} [details]
   */
  constructor(code, { status = 0, field = null, params = {} } = {}) {
    super(code);
    this.name = 'ApiError';
    this.code = code;
    this.status = status;
    this.field = field;
    this.params = params;
  }
}

/** Codes whose text does not stand under web.error.<code>. */
/** @type {Record<string, string>} */
const texts = {
  cross_origin: 'web.error.csrf',
  https_required: 'web.error.csrf',
  preview_not_ready: 'web.error.bad_request',
  preview_expired: 'web.add.expired',
  links_empty: 'web.add.empty',
  collection_required: 'web.add.collection.required',
  collection_invalid: 'web.add.collection.invalid',
  keys_environment: 'web.keys.environment',
  keys_required: 'web.keys.error.required',
  keys_format: 'web.keys.error.format',
  keys_rejected: 'web.keys.error.rejected',
  keys_not_saved: 'web.keys.error.not_saved',
  channel_link: 'web.form.error.link',
  channel_sections: 'web.form.error.sections',
  channel_cron: 'web.form.error.cron',
  channel_quiet: 'web.form.error.quiet',
  channel_number: 'web.form.error.number',
  channel_interval: 'web.form.error.interval'
};

/**
 * @param {string} code
 * @param {(key: string) => boolean} exists
 * @returns {string} the key of the text for this code; a code we do not know is an internal error
 */
export function errorText(code, exists) {
  const key = texts[code] ?? `web.error.${code}`;
  return exists(key) ? key : 'web.error.internal';
}

/**
 * @param {unknown} error
 * @returns {ApiError}
 */
export function asApiError(error) {
  return error instanceof ApiError ? error : new ApiError('internal');
}
