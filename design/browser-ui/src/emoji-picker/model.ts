export type EmojiEntry = {
  emoji: string;
  name: string;
  localizedName?: string;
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

type EmojiRow = [string, string, string, string, Readonly<Record<string, string>>?];

export function unpackEmojiData(groups: readonly (readonly EmojiRow[])[]): EmojiEntry[][] {
  return groups.map((group) =>
    group.map(([emoji, name, localizedName, terms, variants]) => ({
      emoji,
      name,
      localizedName,
      terms,
      variants,
    })),
  );
}

function normalize(text: string) {
  return text.normalize('NFKC').toLowerCase().replaceAll('\uFE0F', '');
}

function matchRank(entry: EmojiEntry, text: string) {
  const names = [entry.name, entry.localizedName ?? ''].map(normalize);
  if (!text || normalize(entry.emoji) === text || names.includes(text)) return 0;
  if (names.some((name) => name.startsWith(text))) return 1;
  if (names.some((name) => name.includes(text))) return 2;
  const haystack = normalize(`${entry.emoji} ${names.join(' ')} ${entry.terms}`);
  return text.split(/\s+/u).every((word) => haystack.includes(word)) ? 3 : -1;
}

export function emojiMatches(entry: EmojiEntry, query: string) {
  return matchRank(entry, normalize(query).trim()) >= 0;
}

export function searchEmoji(entries: readonly EmojiEntry[], query: string) {
  const text = normalize(query).trim();
  const ranks: EmojiEntry[][] = [[], [], [], []];
  for (const entry of entries) ranks[matchRank(entry, text)]?.push(entry);
  return ranks.flat();
}

export function withEmojiTone(
  entry: EmojiEntry,
  tone: number,
  accepts: (emoji: string) => boolean,
) {
  const variant = entry.variants?.[tone];
  return variant && accepts(variant) ? variant : entry.emoji;
}
