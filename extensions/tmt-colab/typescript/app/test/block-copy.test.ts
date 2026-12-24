// @vitest-environment jsdom
import { describe, expect, it } from 'vite-plus/test';
import { applyOps } from '../src/block-apply.js';
import { copiedBlocks } from '../src/block-copy.js';
import { BlockHistory } from '../src/block-history.js';
import { type BlockOp, type BlockRecord, PAGE_PARENT } from '../src/block-model.js';
import { deleteBlocks, insertBlock } from '../src/block-ops.js';
import { insertPasted, pasted } from '../src/block-paste.js';
import { BlockTree } from '../src/block-tree.js';

const block = (id: string, pos: string, extra: Partial<BlockRecord> = {}): BlockRecord => ({
  id,
  type: 'paragraph',
  parent: PAGE_PARENT,
  pos,
  props: {},
  text: id,
  deleted: false,
  ...extra,
});

describe('copied blocks (#9057)', () => {
  const page = [
    block('head', 'B', { type: 'heading', props: { level: 3 }, text: 'A & <b>' }),
    block('rich', 'C', {
      text: '粗體 and link',
      marks: [
        { from: 0, to: 6, mark: 'bold' },
        { from: 3, to: 11, mark: 'link', value: 'https://example.com/?a=1&b=2' },
      ],
    }),
    block('item', 'D', { type: 'list', props: { style: 'number', indent: 2 } }),
    block('done', 'E', { type: 'todo', props: { checked: true } }),
    block('box', 'F', { type: 'card', text: undefined }),
    block('in', 'B', { parent: 'box' }),
    block('code', 'G', { type: 'code', text: 'one\n\n  two' }),
    block('line', 'H', { type: 'divider', text: undefined }),
    block('after', 'I'),
  ];
  const tree = new BlockTree(page);

  it('paste back as the same kinds, texts and marks, in page order', () => {
    const { text, html } = copiedBlocks(tree, [
      'line',
      'code',
      'box',
      'done',
      'item',
      'rich',
      'head',
    ]);
    expect(text).toBe('A & <b>\n\n粗體 and link\n\nitem\n\ndone\n\nin\n\none\n\n  two');
    const result = pasted('paragraph', html, text);
    if (!result || !('blocks' in result)) throw new Error('nothing pasted');
    expect(result.blocks.map(({ type, text, props }) => ({ type, text, props }))).toEqual([
      { type: 'heading', text: 'A & <b>', props: { level: 3 } },
      { type: 'paragraph', text: '粗體 and link', props: undefined },
      { type: 'list', text: 'item', props: { style: 'number', indent: 2 } },
      { type: 'todo', text: 'done', props: { checked: true } },
      { type: 'paragraph', text: 'in', props: undefined },
      { type: 'code', text: 'one\n\n  two', props: undefined },
    ]);
    expect(result.blocks[1]!.marks).toEqual(expect.arrayContaining(page[1]!.marks as never[]));
    expect(result.blocks[1]!.marks).toHaveLength(2);

    let next = 0;
    const made = insertPasted(tree, 'head', result.blocks, () => `new${next++}`);
    const after = new BlockTree(applyOps(page, made.ops));
    expect(after.children().map(({ id }) => id)).toEqual([
      'head',
      ...made.ids,
      'rich',
      'item',
      'done',
      'box',
      'code',
      'line',
      'after',
    ]);
  });

  it('typing that follows a replacement is undone and made again with it', () => {
    const fresh = block('new', '', { text: 'a' });
    const ops: BlockOp[] = [
      insertBlock(tree, { id: 'new', type: 'paragraph', after: 'item', text: 'a' }),
      ...deleteBlocks(tree, ['item', 'done']),
    ];
    const history = new BlockHistory();
    history.replaced(tree, ops, fresh);
    history.typing(fresh, { op: 'text', id: 'new', set: 'abc', base: 'a' }, false);
    const back = history.undo(tree)!;
    expect(
      back
        .filter(({ op }) => op === 'restore')
        .map(({ id }) => id)
        .sort(),
    ).toEqual(['done', 'item']);
    expect(back.filter(({ op }) => op === 'delete').map(({ id }) => id)).toEqual(['new']);
    expect(history.canUndo()).toBe(false);
    expect(history.redo(tree)).toEqual([{ ...ops[0], text: 'abc' }, ...ops.slice(1)]);
    // After a pause the typing is a step of its own.
    history.typing(fresh, { op: 'text', id: 'new', set: 'abcd', base: 'abc' }, true);
    expect(history.undo(tree)).toHaveLength(1);
    expect(history.canUndo()).toBe(true);
  });

  it('undo and redo of a replacement leave marks and the words of another writer whole', () => {
    // As the page sends a step: an insert whose block is a tombstone comes back instead.
    const sent = (blocks: readonly BlockRecord[], ops: readonly BlockOp[]) =>
      applyOps(
        blocks,
        ops.map((op): BlockOp =>
          op.op === 'insert' && blocks.some(({ id, deleted }) => id === op.id && deleted)
            ? { op: 'restore', id: op.id }
            : op,
        ),
      );
    const bold = [{ from: 1, to: 3, mark: 'bold' as const }];
    const marked = [
      block('one', 'B', { text: 'first', marks: bold }),
      block('two', 'C', { text: 'second', marks: bold }),
    ];
    const before = new BlockTree(marked);
    const ops: BlockOp[] = [
      insertBlock(before, { id: 'new', type: 'paragraph', after: 'one', text: 'm' }),
      ...deleteBlocks(before, ['one', 'two']),
    ];
    const history = new BlockHistory();
    const fresh = block('new', '', { text: 'm' });
    history.replaced(before, ops, fresh);
    history.typing(fresh, { op: 'text', id: 'new', set: 'mine', base: 'm' }, false);
    const theirs = sent(sent(marked, ops), [
      { op: 'text', id: 'new', set: 'Theirs and mine', base: 'm', overlap: 'both' },
    ]);
    expect(new BlockTree(theirs).children().map(({ text }) => text)).toEqual(['Theirs and mine']);

    const undone = sent(theirs, history.undo(new BlockTree(theirs))!);
    const back = new BlockTree(undone).children();
    expect(back.map(({ text, marks }) => ({ text, marks }))).toEqual([
      { text: 'first', marks: bold },
      { text: 'second', marks: bold },
    ]);
    const again = sent(undone, history.redo(new BlockTree(undone))!);
    expect(new BlockTree(again).children().map(({ text }) => text)).toEqual(['Theirs and mine']);
  });
});
