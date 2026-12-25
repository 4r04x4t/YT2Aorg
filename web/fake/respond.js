/**
 * @param {number} status
 * @param {string} code
 * @param {string | null} [field]
 * @param {object} [params]
 */
export function fail(status, code, field = null, params = {}) {
  const headers = status === 429 ? { 'Retry-After': String(params.seconds) } : {};
  return { status, headers, body: { error: { code, field, params } } };
}

export const ok = (body) => ({ status: 200, headers: {}, body });
export const nothing = () => ({ status: 204, headers: {}, body: null });
