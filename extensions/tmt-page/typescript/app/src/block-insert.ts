import { INSERT_TYPES, type BlockType } from './block-model.js';

/** One insert-menu entry as the design system's catalog gives it. */
export interface InsertEntry {
  readonly id: string;
  readonly label: string;
  readonly shortcut: string;
  readonly group?: string;
}

/** Not a block: it opens the whiteboard of the page's Chat (#9466). The page adds this row itself. In the
 * design system's catalog it would change the bytes of the published bundle that locked pages name. */
export const WHITEBOARD: InsertEntry = {
  id: 'whiteboard',
  label: 'Whiteboard',
  shortcut: '/board',
  group: 'Media',
};

/**
 * The insert menu's rows for what follows `/` (#6005, spec 插入選單): an entry stays while every
 * word of the query (split at spaces and hyphens, as labels are) starts a word of its label,
 * or its ID or shortcut starts with the query, ignoring case. Exact shortcuts come first, then
 * label prefixes. Within each rank, keep catalog order. Leave out entries the editor cannot make.
 */
export function filterInsert(entries: readonly InsertEntry[], query: string): InsertEntry[] {
  const typed = query.trim().toLowerCase().replace(/^\//, '');
  const makeable = entries.filter(
    ({ id }) => id === WHITEBOARD.id || Object.hasOwn(INSERT_TYPES, id),
  );
  if (!typed) return makeable;
  // Split like the labels are, so a typed visible name ("to-do", "image or file") finds its entry.
  const words = typed.split(/[\s-]+/).filter(Boolean);
  const shortcut = (entry: InsertEntry) => entry.shortcut.toLowerCase().replace(/^\//, '');
  const matches = (entry: InsertEntry) => {
    const label = entry.label.toLowerCase();
    const labelWords = label.split(/[\s-]+/);
    return (
      (words.length > 0 &&
        words.every((word) => labelWords.some((part) => part.startsWith(word)))) ||
      entry.id.toLowerCase().startsWith(typed) ||
      shortcut(entry).startsWith(typed)
    );
  };
  const rank = (entry: InsertEntry) => {
    if (shortcut(entry) === typed) return 0;
    return entry.label.toLowerCase().startsWith(typed) ? 1 : 2;
  };
  return makeable.filter(matches).sort((a, b) => rank(a) - rank(b));
}

/** The block type an entry makes. */
export function insertType(id: string): BlockType {
  const type = INSERT_TYPES[id];
  if (!type) throw new Error(`The insert menu cannot make ${id}.`);
  return type;
}

/** Whether a key typed in a block opens the insert menu: `/` in an empty paragraph. */
export function opensInsert(key: string, block: { type: BlockType; text?: string }): boolean {
  return key === '/' && block.type === 'paragraph' && !block.text;
}
