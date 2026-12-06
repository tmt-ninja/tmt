import { unpackEmojiData, type EmojiEntry } from './model.js';

let catalogue: Promise<EmojiEntry[][]> | undefined;

export function loadEmojiCatalogue() {
  catalogue ??= import('./emoji-data.json').then(
    ({ default: data }) =>
      unpackEmojiData(data as unknown as Parameters<typeof unpackEmojiData>[0]),
    (error: unknown) => {
      catalogue = undefined;
      throw error;
    },
  );
  return catalogue;
}
