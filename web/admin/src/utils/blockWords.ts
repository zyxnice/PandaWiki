// The word list of 设置 → 内容合规 (CardSecurity.tsx). The backend cleans and
// checks the list again when it is saved (domain/qa_setting.go).

/** The limits of the backend. */
export const MAX_BLOCK_WORDS = 1000;
export const MAX_BLOCK_WORD_LENGTH = 50;

/**
 * Adds the words of text, one per line, to current: spaces around a word and
 * empty lines are dropped, a word that is already there is not repeated.
 */
export const addBlockWords = (current: string[], text: string): string[] => [
  ...new Set([
    ...current,
    ...text
      .split(/[\r\n]+/)
      .map(word => word.trim())
      .filter(Boolean),
  ]),
];

/** Characters as the backend counts them (an emoji is one). */
const lengthOf = (word: string) => [...word].length;

/** Why a list cannot be saved, '' when it can. */
export const blockWordsProblem = (words: string[]): string => {
  const long = words.filter(word => lengthOf(word) > MAX_BLOCK_WORD_LENGTH);
  if (long.length) {
    return `“${[...long[0]].slice(0, 10).join('')}…”有 ${lengthOf(
      long[0],
    )} 个字，每个词最多 ${MAX_BLOCK_WORD_LENGTH} 个字`;
  }
  if (words.length > MAX_BLOCK_WORDS) {
    return `现在有 ${words.length} 个词，最多 ${MAX_BLOCK_WORDS} 个`;
  }
  return '';
};
