import { type BlockOp, PAGE_PARENT } from './block-model.js';
import type { BlockTree } from './block-tree.js';
import type { BlockEntry } from './blocks.js';

/** The page's blocks with only topic `id` and what is in it, deleted ones too, for the topic opened
 * on its own (#9479). They are the page's own entries: an edit there is an edit of the page. */
export function aloneBlocks(
  blocks: Readonly<Record<string, BlockEntry>>,
  id: string,
): Record<string, BlockEntry> {
  const kept = new Map<string, boolean>([[id, true]]);
  const inside = (at: string): boolean => {
    const known = kept.get(at);
    if (known !== undefined) return known;
    // A parent that is not there, or a ring of parents, is not in the topic.
    kept.set(at, false);
    const entry = Object.hasOwn(blocks, at) ? blocks[at] : undefined;
    const value = entry !== undefined && inside(entry.parent);
    kept.set(at, value);
    return value;
  };
  return Object.fromEntries(Object.entries(blocks).filter(([at]) => inside(at)));
}

/** `ops` of a gesture in topic `id` opened on its own, where the page around it is not in sight.
 * What would go beside the topic goes in at its end. Nothing, when the gesture would take a block
 * out of the topic, or the topic itself away: that is done on its page. */
export function aloneOps(tree: BlockTree, id: string, ops: readonly BlockOp[]): BlockOp[] {
  if (
    ops.some(
      (op) =>
        (op.op === 'move' && op.parent === PAGE_PARENT) ||
        (op.id === id && ['move', 'delete', 'topic', 'untopic', 'retype'].includes(op.op)) ||
        (op.op === 'insert' && op.parent === PAGE_PARENT && op.type === 'topic'),
    )
  )
    return [];
  let last = tree.children(id).at(-1)?.id ?? null;
  return ops.map((op) => {
    if (op.op !== 'insert' || op.parent !== PAGE_PARENT) return op;
    const placed: BlockOp = { ...op, parent: id, after: last };
    last = op.id;
    return placed;
  });
}
