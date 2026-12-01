export type EmojiEntry = {
  emoji: string;
  name: string;
  terms: string;
  variants?: Readonly<Record<string, string>>;
};

export const EMOJI_CATEGORIES = [
  'Smileys',
  'People',
  'Nature',
  'Food',
  'Activity',
  'Travel',
  'Objects',
  'Symbols',
  'Flags',
] as const;

type EmojiRow = [string, string, string, Readonly<Record<string, string>>?];

export function unpackEmojiData(groups: readonly (readonly EmojiRow[])[]): EmojiEntry[][] {
  return groups.map((group) =>
    group.map(([emoji, name, terms, variants]) => ({ emoji, name, terms, variants })),
  );
}

function normalize(text: string) {
  return text.normalize('NFKC').toLowerCase().replaceAll('\uFE0F', '');
}

export function emojiMatches(entry: EmojiEntry, query: string) {
  const haystack = normalize(`${entry.emoji} ${entry.name} ${entry.terms}`);
  return normalize(query)
    .trim()
    .split(/\s+/u)
    .every((word) => haystack.includes(word));
}

export function searchEmoji(entries: readonly EmojiEntry[], query: string) {
  const text = normalize(query).trim();
  const exact = (entry: EmojiEntry) =>
    normalize(entry.name) === text || normalize(entry.emoji) === text;
  return entries
    .filter((entry) => emojiMatches(entry, text))
    .sort((a, b) => Number(exact(b)) - Number(exact(a)));
}

export function withEmojiTone(
  entry: EmojiEntry,
  tone: number,
  accepts: (emoji: string) => boolean,
) {
  const variant = entry.variants?.[tone];
  return variant && accepts(variant) ? variant : entry.emoji;
}
