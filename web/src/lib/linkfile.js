/**
 * Reads a list of links from a file of the user. Nothing is sent; the text goes into the field.
 * @param {{name: string, size: number, text: () => Promise<string>}} file
 * @param {number} limit in bytes
 * @returns {Promise<{text?: string, problem?: string}>} problem: key of a text
 */
export async function readLinkFile(file, limit) {
  if (!/\.txt$/i.test(file.name)) return { problem: 'web.add.file.not_text' };
  if (file.size > limit) return { problem: 'web.add.file.too_large' };
  const text = await file.text();
  if (text.includes('\u0000')) return { problem: 'web.add.file.not_text' };
  return {
    text: text
      .replace(/^\uFEFF/, '')
      .replaceAll('\r\n', '\n')
      .trim()
  };
}
