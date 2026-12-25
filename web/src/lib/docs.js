const folder = 'https://github.com/4r04x4t/YT2Aorg/blob/main/docs/';

export const configDocs = `${folder}config.md`;

/**
 * The part of the user guide about bot checks and cookies.
 * @param {string} language
 */
export const botCheckGuide = (language) =>
  `${folder}user/web-interface${language === 'hu' ? '.hu' : ''}.md#bot-check`;
