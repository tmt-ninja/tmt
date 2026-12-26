import { describe, expect, it } from 'vitest';
import { applyOps } from '../src/block-apply.js';
import { type BlockOp, type BlockRecord, PAGE_PARENT } from '../src/block-model.js';
import { BlockTree } from '../src/block-tree.js';
import type { BlockEntry } from '../src/blocks.js';
import { aloneBlocks, aloneOps } from '../src/topic-alone.js';

const entry = (type: string, parent: string, pos: string, more: object = {}) =>
  ({ type, parent, pos, props: {}, ...more }) as unknown as BlockEntry;
const PAGE: Record<string, BlockEntry> = {
  before: entry('paragraph', 'root', 'b', { text: 'before' }),
  T: entry('topic', 'root', 'c', { text: 'T' }),
  one: entry('paragraph', 'T', 'b', { text: 'one' }),
  card: entry('card', 'T', 'c'),
  deep: entry('paragraph', 'card', 'b', { text: 'deep' }),
  gone: entry('paragraph', 'T', 'd', { text: 'gone', deleted: true }),
  after: entry('paragraph', 'root', 'd', { text: 'after' }),
  lost: entry('paragraph', 'nobody', 'e', { text: 'lost' }),
  ringA: entry('card', 'ringB', 'f'),
  ringB: entry('card', 'ringA', 'g'),
};
const records = Object.entries(PAGE).map(
  ([id, block]) => ({ deleted: false, ...block, id }) as unknown as BlockRecord,
);

describe('a topic opened on its own', () => {
  it('has the topic and all that is in it, deleted ones too, as the same entries', () => {
    const alone = aloneBlocks(PAGE, 'T');
    expect(Object.keys(alone).toSorted()).toEqual(['T', 'card', 'deep', 'gone', 'one']);
    for (const [id, block] of Object.entries(alone)) expect(block).toBe(PAGE[id]);
  });
  const tree = new BlockTree(records.filter(({ id }) => id in aloneBlocks(PAGE, 'T')));
  it('takes what would go beside it in at its end, in order', () => {
    const line = (id: string, after: string): BlockOp => ({
      op: 'insert',
      id,
      type: 'paragraph',
      parent: PAGE_PARENT,
      after,
      text: id,
    });
    const now = new BlockTree(
      applyOps(records, aloneOps(tree, 'T', [line('x', 'T'), line('y', 'x')])),
    );
    expect(now.children('T').map(({ id }) => id)).toEqual(['one', 'card', 'x', 'y']);
    expect(now.children().some(({ id }) => id === 'x')).toBe(false);
  });
  it('leaves an edit inside as it is', () => {
    const ops: BlockOp[] = [
      { op: 'move', id: 'one', parent: 'T', after: 'card' },
      { op: 'delete', id: 'deep' },
      { op: 'text', id: 'T', set: 'New', base: 'T', overlap: 'both' },
    ];
    expect(aloneOps(tree, 'T', ops)).toEqual(ops);
  });
  it.each<[string, BlockOp]>([
    ['moves a block out', { op: 'move', id: 'one', parent: PAGE_PARENT, after: 'T' }],
    ['deletes the topic', { op: 'delete', id: 'T' }],
    ['makes it a heading', { op: 'untopic', id: 'T' }],
  ])('does nothing for a gesture that %s, whatever else is in it', (_, op) => {
    expect(aloneOps(tree, 'T', [{ op: 'delete', id: 'deep' }, op])).toEqual([]);
  });
});
