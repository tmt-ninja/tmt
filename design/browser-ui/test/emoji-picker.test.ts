import { describe, expect, it } from 'vite-plus/test';
import data from '../src/emoji-picker/emoji-data.json';
import {
  EMOJI_CATEGORIES,
  emojiMatches,
  searchEmoji,
  unpackEmojiData,
  withEmojiTone,
} from '../src/emoji-picker/model.js';

const groups = unpackEmojiData(data as unknown as Parameters<typeof unpackEmojiData>[0]);
const entries = groups.flat();

describe('emoji picker catalogue', () => {
  it('contains all nine categories and unique, published sequences', () => {
    expect(groups).toHaveLength(EMOJI_CATEGORIES.length);
    expect(groups.every((group) => group.length > 0)).toBe(true);
    const all = entries.flatMap((entry) => [entry.emoji, ...Object.values(entry.variants ?? {})]);
    expect(all).toHaveLength(3944);
    expect(new Set(all).size).toBe(all.length);
  });

  it('finds English and Traditional Chinese terms and ignores presentation selectors', () => {
    const rocket = entries.find((entry) => entry.emoji === '🚀')!;
    expect(emojiMatches(rocket, 'ROCKET launch')).toBe(true);
    expect(emojiMatches(rocket, '火箭')).toBe(true);
    expect(emojiMatches(rocket, '火箭 noodle')).toBe(false);
    expect(searchEmoji(entries, 'rocket')[0]).toBe(rocket);
    expect(searchEmoji(entries, '火箭')[0]).toBe(rocket);
    const keyword = { emoji: '🧑‍🚀', name: 'astronaut', terms: 'rocket' };
    const contains = { emoji: '📘', name: 'blue rocket book', terms: '' };
    const prefix = { emoji: '🪑', name: 'rocket chair', terms: '' };
    expect(searchEmoji([keyword, contains, prefix, rocket], 'rocket')).toEqual([
      rocket,
      prefix,
      contains,
      keyword,
    ]);
    const tools = entries.find((entry) => entry.emoji === '🛠️')!;
    expect(emojiMatches(tools, '🛠')).toBe(true);
  });

  it('chooses published tones and falls back when the host refuses one', () => {
    const waving = entries.find((entry) => entry.emoji === '👋')!;
    expect(withEmojiTone(waving, 4, () => true)).toBe('👋🏾');
    expect(withEmojiTone(waving, 0, () => true)).toBe('👋');
    expect(withEmojiTone(waving, 4, () => false)).toBe('👋');
  });
});
