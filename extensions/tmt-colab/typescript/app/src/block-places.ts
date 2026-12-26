import type { BlockRecord } from './block-model.js';
import type { BlockTree } from './block-tree.js';

/** Where the page's own blocks stood when the page was left (#9038). */
export interface BlockPlaces {
  /** The blocks in page order. */
  order: readonly string[];
  /** From a block's top to the next one's, and its own height: what stands between two blocks
   * belongs to the first. */
  sizes: ReadonlyMap<string, readonly [step: number, height: number]>;
  /** The first block in the window, and its top there. */
  anchor?: { id: string; top: number };
}

/** The block that stands for the anchor now, and where in the window its top belongs. The anchor
 * itself, else the next one that is still there: it takes the empty place. At the end of the page
 * the one before it. */
export function anchorNow(
  { order, sizes, anchor }: BlockPlaces,
  has: (id: string) => boolean,
): { id: string; top: number } | undefined {
  if (!anchor) return undefined;
  if (has(anchor.id)) return anchor;
  const from = order.indexOf(anchor.id);
  const next = order.slice(from + 1).find(has);
  if (next) return { id: next, top: Math.max(0, anchor.top) };
  const before = order.slice(0, Math.max(0, from)).findLast(has);
  return before ? { id: before, top: anchor.top - (sizes.get(before)?.[0] ?? 0) } : undefined;
}

/** The room, from its top to the next block's, that a block will take which nobody has drawn yet.
 * It is a low estimate: the page then only grows as its blocks come, and its scrollbar goes one way. */
export function guessStep(tree: BlockTree, block: BlockRecord, column: number): number {
  const text = block.text ?? '';
  // A wide letter takes the room of two.
  const letters = text.length + (text.match(/[\u1100-\uffdc]/g)?.length ?? 0);
  const lines = Math.max(1, Math.ceil(letters / (column / 7)));
  switch (block.type) {
    case 'heading':
      return 48;
    case 'list':
    case 'todo':
      return 4 + 24 * lines;
    case 'code':
      return 48 + 20 * text.split('\n').length;
    case 'divider':
      return 20;
    case 'paragraph':
      return 18 + 24 * lines;
    case 'table':
      return 60 + 36 * tree.rows(block.id).length;
    default:
      return tree
        .children(block.id)
        .reduce((sum, child) => sum + guessStep(tree, child, column), 40);
  }
}

/** How much of its guessed room each kind of block really takes, by the ones already measured: the
 * fonts and the column decide it. A little less than that, so that the page rather grows. */
export function measuredShare(
  measured: Iterable<{ type: string; guessed: number; real: number }>,
): (type: string) => number {
  const sums = new Map<string, [guessed: number, real: number]>();
  const all: [number, number] = [0, 0];
  for (const { type, guessed, real } of measured) {
    const sum = sums.get(type) ?? [0, 0];
    sums.set(type, [sum[0] + guessed, sum[1] + real]);
    all[0] += guessed;
    all[1] += real;
  }
  return (type) => {
    const [guessed, real] = sums.get(type) ?? all;
    return guessed ? (0.97 * real) / guessed : 1;
  };
}

/** The blocks that the window shows, and half a window more on both sides, when `at` stands `top`
 * below the window's top. */
export function nearBlocks(
  ids: readonly string[],
  step: (id: string) => number,
  at: number,
  top: number,
  height: number,
): Set<string> {
  const near = new Set<string>();
  for (let n = at, y = top; n < ids.length && y < height * 1.5; n++) {
    near.add(ids[n]!);
    y += step(ids[n]!);
  }
  for (let n = at - 1, y = top; n >= 0 && y > -height / 2; n--) {
    near.add(ids[n]!);
    y -= step(ids[n]!);
  }
  return near;
}
