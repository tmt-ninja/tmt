import type { BlockTree } from './block-tree.js';

/**
 * Block selection (#6005, spec 選取區塊): Esc turns typing in a block into selecting that block;
 * Shift+↑↓ and Shift+click extend from the anchor over the blocks in reading order. A selection is
 * a contiguous run of drawn blocks; a block the tree no longer draws (deleted or moved away by
 * another writer) leaves it, and an empty selection is none.
 */
export interface BlockSelection {
  /** Where the selection started; Shift extends from here. */
  readonly anchor: string;
  /** The end that moves. */
  readonly focus: string;
  /** The caret stands on this one block, which has no text of its own (#9057): a plain arrow key
   * walks on from it to the next text, near this x. */
  readonly caretX?: number;
  /** The page stays where it is: the mouse is on it, or everything is selected (#9057). */
  readonly still?: boolean;
}

const order = (tree: BlockTree) => tree.flat().map((block) => block.id);

/** A topic that is selected by itself. It means all of the topic, also what is in it (#9479). */
const topicAlone = (tree: BlockTree, { anchor, focus }: BlockSelection) =>
  anchor === focus && tree.get(anchor)?.type === 'topic';

/** The selected blocks in reading order. */
export function selectedIds(
  tree: BlockTree,
  selection: BlockSelection | undefined,
  ids: readonly string[] = order(tree),
): string[] {
  if (!selection) return [];
  const from = ids.indexOf(selection.anchor);
  const to = ids.indexOf(selection.focus);
  if (from < 0 && to < 0) return [];
  if (from < 0 || to < 0) return [ids[Math.max(from, to)]!];
  if (topicAlone(tree, selection)) return ids.filter((id) => tree.within(id, selection.anchor));
  return ids.slice(Math.min(from, to), Math.max(from, to) + 1);
}

/** Esc while typing in `id`: that block alone. */
export function selectBlock(id: string): BlockSelection {
  return { anchor: id, focus: id };
}

/** Shift+↑ / Shift+↓: the focus moves one block, stopping at the page's ends. From a topic that is
 * selected by itself it goes on beside the topic, which stays selected whole. */
export function extendSelection(
  tree: BlockTree,
  selection: BlockSelection,
  direction: 'up' | 'down',
  ids: readonly string[] = order(tree),
): BlockSelection {
  const at = ids.indexOf(selection.focus);
  if (at < 0) return selection;
  if (topicAlone(tree, selection)) {
    const last = ids.findLastIndex((id) => tree.within(id, selection.anchor));
    const beside = ids[direction === 'up' ? at - 1 : last + 1];
    if (beside === undefined) return selection;
    return { anchor: direction === 'up' ? ids[last]! : selection.anchor, focus: beside };
  }
  const next = ids[Math.max(0, Math.min(ids.length - 1, at + (direction === 'up' ? -1 : 1)))]!;
  return { anchor: selection.anchor, focus: next };
}

/** Shift+click on `id`: from the anchor to it. */
export function extendTo(selection: BlockSelection, id: string): BlockSelection {
  return { anchor: selection.anchor, focus: id };
}

/** The selection after the page changed: kept while both ends are still drawn, otherwise only
 * the end still drawn, or none. */
export function settleSelection(
  tree: BlockTree,
  selection: BlockSelection | undefined,
): BlockSelection | undefined {
  if (!selection) return undefined;
  const anchor = tree.visible(selection.anchor);
  const focus = tree.visible(selection.focus);
  if (anchor && focus) return selection;
  if (anchor) return selectBlock(selection.anchor);
  if (focus) return selectBlock(selection.focus);
  return undefined;
}

/** The block beside a selection of `before` that `tree` no longer draws. */
export function besides(
  before: BlockTree,
  selection: BlockSelection,
  tree: BlockTree,
): string | undefined {
  const ids = order(before);
  const ends = [selection.anchor, selection.focus].map((id) => ids.indexOf(id));
  return neighbour(ids, Math.min(...ends), Math.max(...ends), (id) => tree.visible(id));
}

/** The block of `ids` below the ones from `first` to `last`, else the one above; the other way
 * round for a cut, whose paste then goes back to where it was. */
export function neighbour(
  ids: readonly string[],
  first: number,
  last: number,
  stays: (id: string) => boolean,
  cut = false,
): string | undefined {
  const below = ids.slice(last + 1).find(stays);
  const above = ids.slice(0, Math.max(first, 0)).reverse().find(stays);
  return cut ? (above ?? below) : (below ?? above);
}
