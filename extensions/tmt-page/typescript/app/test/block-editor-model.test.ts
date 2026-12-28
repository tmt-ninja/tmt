import { describe, expect, it } from 'vite-plus/test';
import { applyOps } from '../src/block-apply.js';
import {
  type BlockOp,
  type BlockRecord,
  PAGE_PARENT,
  type Parent,
  ROW_TYPE,
  isColumnId,
  newColumnId,
  type TableColumnEdit,
  tableColumns,
} from '../src/block-model.js';
import {
  addRow,
  deleteBlocks,
  duplicateBlock,
  editQuestion,
  QUESTION_TITLE_POINTS,
  insertBlock,
  indentBlock,
  inverseOps,
  joinBlock,
  listNumbers,
  moveBlock,
  newQuestionProps,
  nudgeBlocks,
  QUESTION_CHOICE_BYTES,
  QUESTION_CHOICES,
  questionChoice,
  questionRefusal,
  pasteBlocks,
  retypeBlock,
  turnIntoQuestion,
  splitBlock,
  joinTarget,
} from '../src/block-ops.js';
import { pasted } from '../src/block-paste.js';
import { dropTarget } from '../src/block-drop.js';
import { BlockHistory, RUN_SCALARS, UNDO_DEPTH } from '../src/block-history.js';
import { insertGroups } from '@tmt/browser-ui/blocks';
import { filterInsert, insertType, opensInsert, WHITEBOARD } from '../src/block-insert.js';
import { blockTree } from '../src/block-projection.js';
import { posBetween, posRun, validPos } from '../src/block-pos.js';
import {
  extendSelection,
  extendTo,
  selectBlock,
  selectedIds,
  settleSelection,
} from '../src/block-selection.js';
import { BlockTree } from '../src/block-tree.js';
import { validateProps } from '../src/blocks.js';

const block = (
  id: string,
  pos: string,
  parent: Parent = PAGE_PARENT,
  extra: Partial<BlockRecord> = {},
): BlockRecord => ({
  id,
  type: 'paragraph',
  parent,
  pos,
  props: {},
  text: id,
  deleted: false,
  ...extra,
});
const card = (id: string, pos: string, parent: Parent = PAGE_PARENT) =>
  block(id, pos, parent, { type: 'card', text: undefined });
const ids = (list: readonly BlockRecord[]) => list.map((entry) => entry.id);

/** Apply ops the way the serve does to the flat block map, for round-trip checks: `after` becomes a
 * `pos` between that sibling and the next. */
const apply = applyOps;
/** The ops, then their inverse, leave every block as it was; a block the ops made is left only as a
 * deleted mark, as the data model keeps it. */
function roundTrip(blocks: BlockRecord[], ops: BlockOp[]) {
  const before = new BlockTree(blocks);
  const back = apply(apply(blocks, ops), inverseOps(before, ops));
  const byId = new Map(back.map((entry) => [entry.id, entry]));
  // A moved block is back in its place, with a new pos there.
  const placeless = ({ pos: _pos, ...rest }: BlockRecord) => rest;
  for (const original of blocks)
    expect(placeless(byId.get(original.id)!)).toEqual(placeless(original));
  for (const entry of back)
    if (!blocks.some((original) => original.id === entry.id)) expect(entry.deleted).toBe(true);
  expect(ids(new BlockTree(back).flat())).toEqual(ids(before.flat()));
}

it('puts a block or a row after one that is deleted, where the serve puts it (#9376)', () => {
  const gone = { deleted: true };
  const page = [block('a', 'A'), block('b', 'B', PAGE_PARENT, gone), block('c', 'C')];
  const line = { op: 'insert', id: 'new', type: 'paragraph', parent: PAGE_PARENT } as const;
  expect(ids(new BlockTree(apply(page, [{ ...line, after: 'b', text: '' }])).flat())).toEqual([
    'a',
    'new',
    'c',
  ]);
  const moved = apply(page, [{ op: 'move', id: 'a', parent: PAGE_PARENT, after: 'b' }]);
  expect(moved.find(({ id }) => id === 'a')!.pos > 'B').toBe(true);
  expect(() => apply(page, [{ ...line, after: 'x', text: '' }])).toThrow('is not in');
  const twins = [block('a', 'A'), block('b', 'A', PAGE_PARENT, gone), block('c', 'C')];
  const between = apply(twins, [
    { ...line, after: 'a', text: '' },
    { ...line, id: 'last', after: 'new', text: '' },
  ]);
  expect(ids(new BlockTree(between).flat())).toEqual(['a', 'new', 'last', 'c']);
  const table = [
    block('t', 'A', PAGE_PARENT, { type: 'table', props: { columns: [{ id: 'k', name: 'K' }] } }),
    block('r1', 'A', 't', { type: 'row', ...gone }),
    block('r2', 'B', 't', { type: 'row' }),
  ];
  const added = apply(table, [{ op: 'table', id: 't', action: 'add-row', row: 'r', after: 'r1' }]);
  expect(ids(new BlockTree(added).rows('t'))).toEqual(['r', 'r2']);
});

describe('block positions', () => {
  it('makes a key between any two, at either open end, and keeps order', () => {
    const first = posBetween();
    expect(validPos(first)).toBe(true);
    const keys = [first];
    // Repeatedly between the first two, and at both ends: always strictly in order and valid.
    for (let index = 0; index < 200; index++) {
      const where = index % 3;
      const next =
        where === 0
          ? posBetween(keys[0], keys[1])
          : where === 1
            ? posBetween(undefined, keys[0])
            : posBetween(keys.at(-1));
      expect(validPos(next), next).toBe(true);
      keys.push(next);
      keys.sort();
    }
    expect(new Set(keys).size).toBe(keys.length);
    for (const [index, key] of keys.entries())
      if (index > 0) expect(key > keys[index - 1]!).toBe(true);
  });
  it('fits between keys that differ only past a shared prefix', () => {
    for (const [before, after] of [
      ['1', '2'],
      ['A', 'A1'],
      ['A0V', 'A1'],
      [undefined, '1'],
      ['zzz', undefined],
    ] as const) {
      const key = posBetween(before, after);
      if (before !== undefined) expect(key > before, `${before} < ${key}`).toBe(true);
      if (after !== undefined) expect(key < after, `${key} < ${after}`).toBe(true);
      expect(validPos(key)).toBe(true);
    }
  });
  it('refuses bounds out of order and keys it never makes', () => {
    expect(() => posBetween('B', 'A')).toThrow('out of order');
    expect(() => posBetween('A', 'A')).toThrow('out of order');
    expect(() => posBetween('A0')).toThrow('Not a block position');
    expect(() => posBetween('a-b')).toThrow('Not a block position');
  });
  it('makes a run of ordered keys for a batch', () => {
    const run = posRun(5, 'A', 'B');
    expect(run).toHaveLength(5);
    expect([...run].sort()).toEqual(run);
    expect(run.every((key) => key > 'A' && key < 'B')).toBe(true);
  });
});

describe('the block tree', () => {
  it('orders siblings by pos, then by ID for equal keys from two writers', () => {
    const tree = new BlockTree([block('c', 'V'), block('a', 'k'), block('b', 'V')]);
    expect(ids(tree.children())).toEqual(['b', 'c', 'a']);
  });
  it('hides a deleted block and everything under it, and still knows it for restore', () => {
    const tree = new BlockTree([
      card('box', 'V'),
      block('inside', 'V', 'box'),
      block('after', 'k'),
      { ...card('gone', 'Z'), deleted: true },
      block('under-gone', 'V', 'gone'),
    ]);
    expect(ids(tree.flat())).toEqual(['box', 'inside', 'after']);
    expect(tree.visible('under-gone')).toBe(false);
    expect(tree.get('gone')?.deleted).toBe(true);
  });
  it('keeps table rows out of the drawn blocks and gives each table its rows in order', () => {
    const row = (id: string, pos: string, table: string, deleted = false) =>
      block(id, pos, table, { type: 'row', text: undefined, deleted });
    const tree = new BlockTree([
      block('table', 'V', PAGE_PARENT, { type: 'table', text: undefined }),
      row('r2', 'k', 'table'),
      row('r1', 'F', 'table'),
      row('gone', 'Z', 'table', true),
      block('para', 'k'),
      // A row whose table is missing, or is not a table, is not drawn at all.
      row('stray', 'V', 'nowhere'),
      row('odd', 'V', 'para'),
    ]);
    expect(ids(tree.flat())).toEqual(['table', 'para']);
    expect(ids(tree.rows('table'))).toEqual(['r1', 'r2']);
    expect(tree.visible('r1')).toBe(false);
    // A cell's draft names its row: the row is on the page while its table draws it (#6749).
    expect(tree.holds('r1', 'table')).toBe(true);
    expect(tree.holds('gone', 'table')).toBe(false);
    expect(tree.holds('r1', 'para')).toBe(false);
    expect(tree.holds('para')).toBe(true);
    expect(tree.holds('r1')).toBe(false);
    // A deleted table takes its rows with it.
    const deleted = new BlockTree([
      block('table', 'V', PAGE_PARENT, { type: 'table', text: undefined, deleted: true }),
      row('r1', 'F', 'table'),
    ]);
    expect(deleted.rows('table')).toEqual([]);
    expect(deleted.holds('r1', 'table')).toBe(false);
  });
  it('draws a block whose parent is missing or cannot hold blocks at the top level', () => {
    const tree = new BlockTree([
      block('para', 'V'),
      block('lost', 'k', 'nowhere'),
      block('under-para', 'Z', 'para'),
    ]);
    expect(ids(tree.children())).toEqual(['para', 'under-para', 'lost']);
    expect(tree.parentOf('lost')).toBe(PAGE_PARENT);
  });
  it('draws cards that two merged moves put inside each other at the top level, each once', () => {
    // Two writers moved card b into card a and a into b at once: neither card can hold the other.
    const tree = new BlockTree([card('a', 'V', 'b'), card('b', 'k', 'a'), block('x', 'k', 'b')]);
    expect(ids(tree.flat())).toEqual(['a', 'b', 'x']);
    expect(tree.parentOf('a')).toBe(PAGE_PARENT);
    expect(tree.parentOf('b')).toBe(PAGE_PARENT);
    // A block that is its own parent.
    expect(ids(new BlockTree([card('self', 'V', 'self')]).flat())).toEqual(['self']);
  });
});

describe('gestures to ops, and undo', () => {
  const page = () => [
    block('one', 'F'),
    card('box', 'V'),
    block('in-a', 'V', 'box'),
    block('in-b', 'k', 'box'),
    block('two', 'k'),
  ];
  it('duplicates a block right after it, and a card with copies of its blocks', () => {
    let next = 0;
    const id = () => `copy-${++next}`;
    const tree = new BlockTree(page());
    const card = duplicateBlock(tree, 'box', id);
    expect(card.map((op) => op.op === 'insert' && [op.id, op.parent, op.after])).toEqual([
      ['copy-1', PAGE_PARENT, 'box'],
      ['copy-2', 'copy-1', null],
      ['copy-3', 'copy-1', 'copy-2'],
    ]);
    const after = new BlockTree(apply(page(), card));
    expect(ids(after.children())).toEqual(['one', 'box', 'copy-1', 'two']);
    expect(ids(after.children('copy-1'))).toEqual(['copy-2', 'copy-3']);
    roundTrip(page(), card);
  });
  it('inserts after a block, first in a card, and refuses a parent that cannot hold blocks', () => {
    const tree = new BlockTree(page());
    const after = insertBlock(tree, { id: 'new', type: 'paragraph', after: 'one' });
    expect(after).toMatchObject({ op: 'insert', parent: PAGE_PARENT });
    expect(ids(new BlockTree(apply(page(), [after])).children())).toEqual([
      'one',
      'new',
      'box',
      'two',
    ]);
    const first = insertBlock(tree, { id: 'top', type: 'todo', parent: 'box' });
    expect(ids(new BlockTree(apply(page(), [first])).children('box'))).toEqual([
      'top',
      'in-a',
      'in-b',
    ]);
    expect(() => insertBlock(tree, { id: 'x', type: 'paragraph', parent: 'one' })).toThrow(
      'cannot hold',
    );
    roundTrip(page(), [after]);
  });
  it('moves by drop: into a card, out of it, a drop in place is nothing, never into itself', () => {
    const tree = new BlockTree(page());
    const into = moveBlock(tree, 'two', 'box', 1);
    expect(ids(new BlockTree(apply(page(), into)).children('box'))).toEqual([
      'in-a',
      'two',
      'in-b',
    ]);
    roundTrip(page(), into);
    const out = moveBlock(tree, 'in-b', PAGE_PARENT, 0);
    expect(ids(new BlockTree(apply(page(), out)).children())).toEqual([
      'in-b',
      'one',
      'box',
      'two',
    ]);
    roundTrip(page(), out);
    expect(moveBlock(tree, 'one', PAGE_PARENT, 0)).toEqual([]);
    expect(moveBlock(tree, 'one', PAGE_PARENT, 1)).toEqual([]);
    // A block never goes inside itself, and a card never inside a card.
    expect(() => moveBlock(tree, 'box', 'box', 0)).toThrow('inside itself');
    const pair = new BlockTree([...page(), card('other', 'z')]);
    expect(() => moveBlock(pair, 'other', 'box', 0)).toThrow('card cannot hold a card');
    expect(() => insertBlock(tree, { id: 'c', type: 'card', parent: 'box' })).toThrow(
      'card cannot hold a card',
    );
    expect(() => moveBlock(tree, 'one', 'two', 0)).toThrow('cannot hold');
  });
  it('nudges within siblings, leaves a card at its edge, and stays at the page edge', () => {
    const tree = new BlockTree(page());
    const order = (ops: BlockOp[], parent: Parent = PAGE_PARENT) =>
      ids(new BlockTree(apply(page(), ops)).children(parent));
    expect(order(nudgeBlocks(tree, ['two'], 'up'))).toEqual(['one', 'two', 'box']);
    expect(order(nudgeBlocks(tree, ['one'], 'down'))).toEqual(['box', 'one', 'two']);
    expect(order(nudgeBlocks(tree, ['in-a'], 'up'))).toEqual(['one', 'in-a', 'box', 'two']);
    expect(order(nudgeBlocks(tree, ['in-b'], 'down'))).toEqual(['one', 'box', 'in-b', 'two']);
    expect(nudgeBlocks(tree, ['one'], 'up')).toEqual([]);
    expect(nudgeBlocks(tree, ['two'], 'down')).toEqual([]);
    roundTrip(page(), nudgeBlocks(tree, ['in-a'], 'up'));
  });
  it('moves the direct children of the nearest shared parent and undoes them together', () => {
    const records = [...page(), block('in-c', 't', 'box'), block('three', 't')];
    const tree = new BlockTree(records);
    const check = (
      selection: string[],
      direction: 'up' | 'down',
      top: string[],
      inside: string[],
    ) => {
      const ops = nudgeBlocks(tree, selection, direction);
      const moved = new BlockTree(apply(records, ops));
      expect(ids(moved.children())).toEqual(top);
      expect(ids(moved.children('box'))).toEqual(inside);
      roundTrip(records, ops);
    };
    const top = ['one', 'box', 'two', 'three'];
    const inside = ['in-a', 'in-b', 'in-c'];
    check(['in-a', 'in-b'], 'down', top, ['in-c', 'in-a', 'in-b']);
    check(['in-b', 'in-c'], 'up', top, ['in-b', 'in-c', 'in-a']);
    check(['in-a', 'in-b'], 'up', ['one', 'in-a', 'in-b', 'box', 'two', 'three'], ['in-c']);
    check(['in-b', 'in-c'], 'down', ['one', 'box', 'in-b', 'in-c', 'two', 'three'], ['in-a']);
    check(['in-b', 'in-c', 'two'], 'down', ['one', 'three', 'box', 'two'], inside);
    check(['one', 'box', 'in-a'], 'down', ['two', 'one', 'box', 'three'], inside);
    check(['in-c', 'two'], 'up', ['box', 'two', 'one', 'three'], inside);
    expect(nudgeBlocks(tree, ['one', 'box', 'in-a'], 'up')).toEqual([]);
    expect(nudgeBlocks(tree, ['two', 'three'], 'down')).toEqual([]);
  });
  it('deletes each selected block once, in reading order, and undo restores them', () => {
    const tree = new BlockTree(page());
    const ops = deleteBlocks(tree, ['two', 'in-a', 'box', 'two']);
    expect(ops).toEqual([
      { op: 'delete', id: 'box' },
      { op: 'delete', id: 'two' },
    ]);
    expect(ids(new BlockTree(apply(page(), ops)).flat())).toEqual(['one']);
    roundTrip(page(), ops);
  });
  it('splits at the caret and joins back into the text block before it', () => {
    const blocks = [block('one', 'F', PAGE_PARENT, { text: 'Hello world' }), block('two', 'V')];
    const tree = new BlockTree(blocks);
    const split = splitBlock(tree, 'one', 5, 'tail');
    expect(split).toEqual([
      { op: 'text', id: 'one', set: 'Hello', base: 'Hello world', overlap: 'both' },
      expect.objectContaining({ op: 'insert', id: 'tail', type: 'paragraph', text: ' world' }),
    ]);
    // The focused block's typing not sent yet goes in the same batch, from its base; offsets
    // count scalar values.
    expect(splitBlock(tree, 'one', 2, 'cut', { text: '😀a b', base: 'Hello world' })).toEqual([
      { op: 'text', id: 'one', set: '😀a', base: 'Hello world', overlap: 'both' },
      expect.objectContaining({ op: 'insert', id: 'cut', text: ' b' }),
    ]);
    const after = apply(blocks, split);
    expect(ids(new BlockTree(after).children())).toEqual(['one', 'tail', 'two']);
    roundTrip(blocks, split);
    // Backspace at the start of the new block puts it back.
    const join = joinBlock(new BlockTree(after), 'tail');
    expect(new BlockTree(apply(after, join)).get('one')?.text).toBe('Hello world');
    expect(new BlockTree(apply(after, join)).visible('tail')).toBe(false);
    // At the end of a block, Enter makes an empty block and changes no text.
    expect(splitBlock(tree, 'one', 11, 'empty')).toEqual([
      expect.objectContaining({ op: 'insert', id: 'empty', text: '' }),
    ]);
    // The joined block's unsent typing is what moves.
    expect(joinBlock(new BlockTree(after), 'tail', ' there')[0]).toEqual({
      op: 'text',
      id: 'one',
      set: 'Hello there',
      base: 'Hello',
      overlap: 'both',
    });
    // Nothing text-like before it: no join.
    expect(joinBlock(new BlockTree(page()), 'in-a')).toEqual([]);
  });
  it('undoes a props change key by key, unsetting keys that were not there', () => {
    const blocks = [block('todo', 'V', PAGE_PARENT, { type: 'todo', props: { done: false } })];
    const ops: BlockOp[] = [
      { op: 'props', id: 'todo', set: { done: true, due: '11-08' }, unset: [] },
    ];
    expect(inverseOps(new BlockTree(blocks), ops)).toEqual([
      { op: 'props', id: 'todo', set: { done: false }, unset: ['due'] },
    ]);
    roundTrip(blocks, ops);
  });
});

describe('undo history', () => {
  it('undoes and redoes gestures in order, and a new gesture clears redo', () => {
    const blocks = [block('one', 'F'), block('two', 'V')];
    const history = new BlockHistory();
    const tree = new BlockTree(blocks);
    const moved = moveBlock(tree, 'two', PAGE_PARENT, 0);
    history.record(tree, moved);
    const after = apply(blocks, moved);
    const removed = deleteBlocks(new BlockTree(after), ['one']);
    history.record(new BlockTree(after), removed);
    expect(history.undo(new BlockTree([]))).toEqual([{ op: 'restore', id: 'one' }]);
    expect(history.undo(new BlockTree([]))).toEqual([
      { op: 'move', id: 'two', parent: PAGE_PARENT, after: 'one' },
    ]);
    expect(history.undo(new BlockTree([]))).toBeUndefined();
    expect(history.redo(new BlockTree([]))).toEqual(moved);
    expect(history.canRedo()).toBe(true);
    history.record(tree, [{ op: 'delete', id: 'two' }]);
    expect(history.canRedo()).toBe(false);
    // A gesture that changed nothing is not an undo step.
    history.record(tree, []);
    expect(history.undo(new BlockTree([]))).toEqual([{ op: 'restore', id: 'two' }]);
  });
  it('keeps at most UNDO_DEPTH gestures', () => {
    const tree = new BlockTree([block('one', 'F')]);
    const history = new BlockHistory();
    for (let index = 0; index < UNDO_DEPTH + 5; index++)
      history.record(tree, [
        { op: 'text', id: 'one', set: String(index + 1), base: String(index) },
      ]);
    let count = 0;
    while (history.undo(new BlockTree([]))) count++;
    expect(count).toBe(UNDO_DEPTH);
  });
});

describe('block selection', () => {
  const tree = new BlockTree([
    block('one', 'F'),
    card('box', 'V'),
    block('in-a', 'V', 'box'),
    block('two', 'k'),
  ]);
  it('Esc selects one block; Shift+arrows extend in reading order and stop at the ends', () => {
    let selection = selectBlock('box');
    expect(selectedIds(tree, selection)).toEqual(['box']);
    selection = extendSelection(tree, selection, 'down');
    expect(selectedIds(tree, selection)).toEqual(['box', 'in-a']);
    selection = extendSelection(tree, extendSelection(tree, selection, 'down'), 'down');
    expect(selectedIds(tree, selection)).toEqual(['box', 'in-a', 'two']);
    selection = extendTo(selection, 'one');
    expect(selectedIds(tree, selection)).toEqual(['one', 'box']);
    expect(selectedIds(tree, extendSelection(tree, selection, 'up'))).toEqual(['one', 'box']);
  });
  it('a selection follows the page: an end another writer deleted leaves it', () => {
    const selection = extendTo(selectBlock('one'), 'two');
    const changed = new BlockTree([
      block('one', 'F'),
      card('box', 'V'),
      block('in-a', 'V', 'box'),
      { ...block('two', 'k'), deleted: true },
    ]);
    expect(settleSelection(changed, selection)).toEqual(selectBlock('one'));
    expect(settleSelection(new BlockTree([]), selection)).toBeUndefined();
    expect(settleSelection(tree, selection)).toBe(selection);
    // Deleting the selection deletes the card with what is in it, once.
    expect(deleteBlocks(tree, selectedIds(tree, extendTo(selectBlock('box'), 'in-a')))).toEqual([
      { op: 'delete', id: 'box' },
    ]);
  });
});

describe('typing runs in the one history (#6742)', () => {
  const before = block('p', 'F', PAGE_PARENT, { text: 'Hi' });
  const text = (set: string, base: string) => ({ op: 'text' as const, id: 'p', set, base });
  it('joins typing in one block into one step until a pause, a gesture or another writer', () => {
    const history = new BlockHistory();
    history.typing(before, text('Hi th', 'Hi'), false);
    history.typing(before, text('Hi there', 'Hi th'), false);
    // A pause starts a new step.
    history.typing(before, text('Hi there. Ok', 'Hi there'), true);
    expect(history.undo(new BlockTree([]))).toEqual([
      { op: 'text', id: 'p', set: 'Hi there', base: 'Hi there. Ok', overlap: 'both' },
    ]);
    expect(history.undo(new BlockTree([]))).toEqual([
      { op: 'text', id: 'p', set: 'Hi', base: 'Hi there', overlap: 'both' },
    ]);
    // Redo makes them again, in order, each from where it started.
    expect(history.redo(new BlockTree([]))).toEqual([
      { op: 'text', id: 'p', set: 'Hi there', base: 'Hi', overlap: 'both' },
    ]);
    expect(history.redo(new BlockTree([]))).toEqual([
      { op: 'text', id: 'p', set: 'Hi there. Ok', base: 'Hi there', overlap: 'both' },
    ]);
  });
  it("ends a run at another gesture, at another writer's change, and at about a paragraph", () => {
    const history = new BlockHistory();
    history.typing(before, text('Hi a', 'Hi'), false);
    history.record(new BlockTree([before]), [
      { op: 'props', id: 'p', set: { tone: 'muted' }, unset: [] },
    ]);
    history.typing(before, text('Hi ab', 'Hi a'), false);
    // Someone else changed the text in between: the base moved, so this is a new step.
    history.typing(before, text('Hi abX c', 'Hi abX'), false);
    const long = 'x'.repeat(RUN_SCALARS);
    history.typing(before, text(`Hi abX c${long}`, 'Hi abX c'), false);
    const steps: unknown[] = [];
    for (let op = history.undo(new BlockTree([])); op; op = history.undo(new BlockTree([])))
      steps.push(op);
    expect(steps).toHaveLength(5);
  });
  it('runs typing in a table cell as its own step, apart from the same row’s other cells', () => {
    const row = { ...block('r', 'F', 't', { text: undefined }), cells: { a: 'Go', b: '' } };
    const cell = (column: string, text: string, base: string) =>
      ({ op: 'table', id: 't', action: 'set-cell', row: 'r', column, text, base }) as const;
    const history = new BlockHistory();
    history.typing(row, cell('a', 'Go o', 'Go'), false);
    history.typing(row, cell('a', 'Go on', 'Go o'), false);
    history.typing(row, cell('b', 'x', ''), false);
    const back = (column: string, text: string, base: string) => [
      { ...cell(column, text, base), overlap: 'both' },
    ];
    expect(history.undo(new BlockTree([]))).toEqual(back('b', '', 'x'));
    expect(history.undo(new BlockTree([]))).toEqual(back('a', 'Go', 'Go on'));
    expect(history.undo(new BlockTree([]))).toBeUndefined();
    expect(history.redo(new BlockTree([]))).toEqual(back('a', 'Go on', 'Go'));
  });
});

describe('Turn into (#6742)', () => {
  const page = () => [
    block('p', 'F', PAGE_PARENT, {
      text: 'Ship it',
      props: { tone: 'muted' },
      marks: [{ from: 0, to: 4, mark: 'bold' }],
    }),
    block('l', 'V', PAGE_PARENT, {
      type: 'list',
      text: 'item',
      props: { style: 'number', indent: 1 },
    }),
    block('t', 'k', PAGE_PARENT, { type: 'table', text: undefined, props: {} }),
  ];
  it('retypes in place, keeping the ID, the text and the props both types have', () => {
    const tree = new BlockTree(page());
    // The op names no props: those both types have stay as the page holds them when it lands.
    const heading = retypeBlock(tree, 'p', 'heading-3');
    expect(heading).toEqual([{ op: 'retype', id: 'p', type: 'heading', level: 3 }]);
    expect(new BlockTree(apply(page(), heading)).get('p')!.props).toEqual({ level: 3 });
    // A list's indent stays when it becomes a to-do; its numbering style does not.
    const todo = retypeBlock(tree, 'l', 'todo');
    expect(todo).toEqual([{ op: 'retype', id: 'l', type: 'todo' }]);
    expect(new BlockTree(apply(page(), todo)).get('l')!.props).toEqual({ indent: 1 });
    // Another writer's indent, set before the op lands, stays.
    const moved = apply(page(), [{ op: 'props', id: 'l', set: { indent: 2 }, unset: [] }]);
    expect(new BlockTree(apply(moved, todo)).get('l')!.props).toEqual({ indent: 2 });
    // A heading changing level is a props edit; the same type is nothing.
    const level2 = new BlockTree(apply(page(), retypeBlock(tree, 'p', 'heading-2')));
    expect(retypeBlock(level2, 'p', 'heading-3')).toEqual([
      { op: 'props', id: 'p', set: { level: 3 }, unset: [] },
    ]);
    expect(retypeBlock(level2, 'p', 'heading-2')).toEqual([]);
    expect(() => retypeBlock(tree, 't', 'paragraph')).toThrow('Only a text block');
  });
  it('turns a text block into a question in one undoable step, its text the title (#7452)', () => {
    const tree = new BlockTree(page());
    const draft = {
      title: 'Ship it?',
      description: ' Both pass review. ',
      kind: 'single' as const,
      choices: ['Yes', ' ', 'No'],
    };
    const ops = turnIntoQuestion(tree, 'p', draft);
    expect(ops).toEqual([
      { op: 'text', id: 'p', set: 'Ship it?', base: 'Ship it', overlap: 'both' },
      {
        op: 'retype',
        id: 'p',
        type: 'question',
        props: {
          kind: 'single',
          choices: ['Yes', 'No'],
          other: true,
          description: 'Both pass review.',
        },
      },
    ]);
    const turned = new BlockTree(apply(page(), ops)).get('p')!;
    expect([turned.type, turned.text, turned.marks]).toEqual(['question', 'Ship it?', []]);
    expect(() => validateProps('question', turned.props)).not.toThrow();
    // One undo brings back the paragraph, its props, its text and its marks.
    roundTrip(page(), ops);
    // A short answer has no choices; the title unchanged needs no text op.
    expect(turnIntoQuestion(tree, 'p', { ...draft, title: 'Ship it', kind: 'short' })).toEqual([
      {
        op: 'retype',
        id: 'p',
        type: 'question',
        props: { kind: 'short', description: 'Both pass review.' },
      },
    ]);
    // Nothing for what the serve refuses, nor for a block that is not text.
    for (const refused of [
      { ...draft, title: ' ' },
      { ...draft, title: 'x'.repeat(201) },
      { ...draft, description: '  ' },
      { ...draft, description: 'x'.repeat(2001) },
    ])
      expect(turnIntoQuestion(tree, 'p', refused)).toEqual([]);
    expect(turnIntoQuestion(tree, 't', draft)).toEqual([]);
  });
  it('turning a topic into an H3 clears its mark in the same step (#7243)', () => {
    const topic = apply(page(), [
      ...retypeBlock(new BlockTree(page()), 'p', 'heading-2'),
      { op: 'props', id: 'p', set: { topic: true }, unset: [] },
    ]);
    const ops = retypeBlock(new BlockTree(topic), 'p', 'heading-3');
    expect(ops).toEqual([{ op: 'props', id: 'p', set: { level: 3 }, unset: ['topic'] }]);
    expect(new BlockTree(apply(topic, ops)).get('p')!.props).toEqual({ level: 3 });
  });
  it('keeps a shared prop only with a value the new type allows', () => {
    // A callout's tone is not a paragraph's, nor a muted paragraph's a callout's: each turns
    // without it, as the serve does, instead of a batch the serve refuses.
    const toned = [
      ...page(),
      block('c', 'z', PAGE_PARENT, {
        type: 'callout',
        text: 'Wait',
        props: { tone: 'waiting', heading: 'Hold' },
      }),
    ];
    const tree = new BlockTree(toned);
    for (const [id, into, type] of [
      ['c', 'paragraph', 'paragraph'],
      ['p', 'callout', 'callout'],
    ] as const) {
      const turned = new BlockTree(apply(toned, retypeBlock(tree, id, into))).get(id)!;
      expect([turned.type, turned.props]).toEqual([type, {}]);
      expect(() => validateProps(type, turned.props)).not.toThrow();
    }
  });
  it('into code drops the marks, and one undo brings back the type, props and marks', () => {
    const ops = retypeBlock(new BlockTree(page()), 'p', 'code');
    const after = new BlockTree(apply(page(), ops)).get('p')!;
    expect([after.type, after.props, after.marks ?? [], after.text]).toEqual([
      'code',
      {},
      [],
      'Ship it',
    ]);
    roundTrip(page(), ops);
    const back = new BlockTree(
      apply(apply(page(), ops), inverseOps(new BlockTree(apply(page(), [])), ops)),
    ).get('p')!;
    expect([back.type, back.props, back.marks]).toEqual([
      'paragraph',
      { tone: 'muted' },
      [{ from: 0, to: 4, mark: 'bold' }],
    ]);
  });
});

describe('paste (#6742)', () => {
  const bytes = (text: string) => new TextEncoder().encode(text).length;
  it('a paragraph longer than a block goes on in the next one, not a letter lost (#9122)', () => {
    const limit = 64 * 1024;
    const sentence = 'One sentence with a **bold** word, and “a quoted end.” ';
    const texts: Record<string, string> = {
      sentences: sentence.repeat(1500),
      Chinese: '這是一句話，有逗號。「還有一句！」'.repeat(1500),
      'words without a sentence end': 'word after word '.repeat(5000),
      'no white space': 'x'.repeat(80_000),
      'joined characters': '👩‍👩‍👧é'.repeat(4000),
    };
    for (const [name, text] of Object.entries(texts)) {
      for (const beside of [
        { before: '', after: '' },
        { before: 'Before ', after: ' after' },
        { before: 'b'.repeat(limit - 1), after: 'a'.repeat(limit) },
      ]) {
        const { blocks } = pasted('paragraph', '', text, beside)!;
        const all = blocks.map((block) => block.text);
        expect(blocks.length, name).toBeGreaterThan(1);
        expect(all.join(''), name).toBe(text.replaceAll('**', ''));
        for (const [at, one] of all.entries())
          expect(
            bytes((at ? '' : beside.before) + one + (at === all.length - 1 ? beside.after : '')),
            name,
          ).toBeLessThanOrEqual(limit);
        const cuts = all.slice(0, -1).filter(Boolean);
        if (name === 'sentences') {
          for (const one of cuts) expect(one).toMatch(/end\.” $/);
          for (const block of blocks)
            for (const mark of block.marks)
              expect([...block.text].slice(mark.from, mark.to).join('')).toBe('bold');
          expect(blocks.flatMap((block) => block.marks)).toHaveLength(1500);
        }
        if (name === 'Chinese') for (const one of cuts) expect(one).toMatch(/[。」]$/);
        if (name.startsWith('words')) for (const one of cuts) expect(one).toMatch(/ $/);
        if (name.startsWith('joined')) for (const one of cuts) expect(one).not.toMatch(/\u200d$/);
      }
    }
    // A block of code takes the editor's own paste.
    expect(pasted('code', '', texts.sentences!)).toBeUndefined();
  });
  it('splits plain text at blank lines, keeps a single line feed, and leaves the rest to the editor', () => {
    expect(pasted('paragraph', '', 'One\nstill one\n\n\nTwo\r\n\r\nThree')).toEqual({
      blocks: [
        { type: 'paragraph', text: 'One\nstill one', marks: [] },
        { type: 'paragraph', text: 'Two', marks: [] },
        { type: 'paragraph', text: 'Three', marks: [] },
      ],
    });
    // One paragraph with no URL, or anything pasted into code, is the editor's own paste.
    expect(pasted('paragraph', '', 'One line\nand another')).toBeUndefined();
    expect(pasted('paragraph', '', 'write to mailto:a@b.example')).toBeUndefined();
    expect(pasted('code', '', 'a\n\nb')).toBeUndefined();
    expect(pasted('code', '', 'https://a.example')).toBeUndefined();
    // A diagram's source is plain too: Mermaid text never turns into blocks (#6746), though the same
    // text pasted into a paragraph would.
    expect(pasted('paragraph', '', 'flowchart LR\n\nA --> B')).toBeDefined();
    expect(pasted('diagram', '', 'flowchart LR\n\nA --> B')).toBeUndefined();
    // However many there are, each becomes its block: the page decides what it has room for (#9122).
    const many = Array.from({ length: 5000 }, (_, at) => `p${at}`);
    const texts = (text: string) =>
      pasted('paragraph', '', text)?.blocks.map((block) => block.text);
    expect(texts(many.join('\n\n'))).toEqual(many);
    expect(texts(many.map((text) => `- ${text}`).join('\n'))).toEqual(many);
  });
  it('turns pasted inline Markdown and HTML strike, underline and highlight into marks (#7218)', () => {
    const mark = (from: number, to: number, name: string, value?: string) => ({
      from,
      to,
      mark: name,
      ...(value && { value }),
    });
    // Plain text: its inline Markdown, spans included, and its bare URL after it.
    expect(
      pasted('paragraph', '', 'Ship **Fri**, ~~old~~ [now]{.highlight-yellow} https://a.example'),
    ).toEqual({
      blocks: [
        {
          type: 'paragraph',
          text: 'Ship Fri, old now https://a.example',
          marks: [
            mark(5, 8, 'bold'),
            mark(10, 13, 'strike'),
            mark(14, 17, 'highlight', 'yellow'),
            mark(18, 35, 'link', 'https://a.example'),
          ],
        },
      ],
    });
    // A pasted list converts its items once: an escaped delimiter stays literal (review on #7225).
    expect(pasted('paragraph', '', String.raw`- \*\*literal\*\*` + '\n- **b**')).toEqual({
      blocks: [
        { type: 'list', text: '**literal**', marks: [], props: { style: 'bullet' } },
        { type: 'list', text: 'b', marks: [mark(0, 1, 'bold')], props: { style: 'bullet' } },
      ],
    });
    // A heading over a list keeps its level, in the page's two heading sizes.
    expect(pasted('paragraph', '', '# Plan\n\n- a\n\n### Notes')).toEqual({
      blocks: [
        { type: 'heading', text: 'Plan', marks: [], props: { level: 2 } },
        { type: 'list', text: 'a', marks: [], props: { style: 'bullet' } },
        { type: 'heading', text: 'Notes', marks: [], props: { level: 3 } },
      ],
    });
    // An escape alone changes the text; code takes it as typed.
    expect(pasted('paragraph', '', String.raw`\*not italic\*`)).toEqual({
      blocks: [{ type: 'paragraph', text: '*not italic*', marks: [] }],
    });
    expect(pasted('paragraph', '', 'no markdown here')).toBeUndefined();
    expect(pasted('code', '', '**a**')).toBeUndefined();
  });
  it('links the bare URLs it pastes, except in code and in text already linked (#7202)', () => {
    const link = (from: number, to: number, value: string) => ({ from, to, mark: 'link', value });
    // A lone URL at the caret, and one in a line of text.
    expect(pasted('paragraph', '', ' https://github.com/tmt-ninja/tmt/pull/1 ')).toEqual({
      blocks: [
        {
          type: 'paragraph',
          text: ' https://github.com/tmt-ninja/tmt/pull/1 ',
          marks: [link(1, 40, 'https://github.com/tmt-ninja/tmt/pull/1')],
        },
      ],
    });
    expect(pasted('todo', '', 'Read https://a.example.')).toEqual({
      blocks: [
        {
          type: 'paragraph',
          text: 'Read https://a.example.',
          marks: [link(5, 22, 'https://a.example')],
        },
      ],
    });
    // Code keeps its mark; the URL a Markdown link's text shows is linked.
    expect(
      pasted(
        'paragraph',
        '',
        '- see `https://x.example` and https://y.example\n- [docs](https://d.example)',
      ),
    ).toEqual({
      blocks: [
        {
          type: 'list',
          text: 'see https://x.example and https://y.example',
          marks: [{ from: 4, to: 21, mark: 'code' }, link(26, 43, 'https://y.example')],
          props: { style: 'bullet' },
        },
        {
          type: 'list',
          text: 'docs (https://d.example)',
          marks: [link(6, 23, 'https://d.example')],
          props: { style: 'bullet' },
        },
      ],
    });
  });
  it('keeps nested Markdown list styles, depths, sibling order and scalar marks', () => {
    expect(
      pasted('paragraph', '', '- Plan\n  1. **📎 links**\n     - Check draft\n- Publish'),
    ).toEqual({
      blocks: [
        { type: 'list', text: 'Plan', marks: [], props: { style: 'bullet' } },
        {
          type: 'list',
          text: '📎 links',
          marks: [{ from: 0, to: 7, mark: 'bold' }],
          props: { style: 'number', indent: 1 },
        },
        { type: 'list', text: 'Check draft', marks: [], props: { style: 'bullet', indent: 2 } },
        { type: 'list', text: 'Publish', marks: [], props: { style: 'bullet' } },
      ],
    });
  });
  it('makes one gesture: the first part joins the text before the caret, the last takes the rest', () => {
    const tree = new BlockTree([
      block('one', 'F', PAGE_PARENT, {
        text: 'Hello world',
        marks: [{ from: 6, to: 11, mark: 'bold' }],
      }),
      block('two', 'V'),
    ]);
    const blocks = [
      { type: 'paragraph' as const, text: 'A', marks: [] },
      { type: 'heading' as const, text: 'Big', marks: [], props: { level: 2 } },
      {
        type: 'list' as const,
        text: 'item',
        marks: [{ from: 0, to: 4, mark: 'italic' as const }],
        props: { style: 'bullet' },
      },
    ];
    const paste = pasteBlocks(tree, 'one', { from: 5, to: 6 }, undefined, blocks, ['h', 'l']);
    expect(paste.ops).toEqual([
      { op: 'text', id: 'one', set: 'HelloA', base: 'Hello world', overlap: 'both' },
      {
        op: 'insert',
        id: 'h',
        type: 'heading',
        parent: PAGE_PARENT,
        after: 'one',
        props: { level: 2 },
        text: 'Big',
      },
      {
        op: 'insert',
        id: 'l',
        type: 'list',
        parent: PAGE_PARENT,
        after: 'h',
        props: { style: 'bullet' },
        text: 'itemworld',
      },
      { op: 'text', id: 'l', format: { from: 0, to: 4, mark: 'italic', value: true } },
      // The bold rest of the line follows it into the last block.
      { op: 'text', id: 'l', format: { from: 4, to: 9, mark: 'bold', value: true } },
    ]);
    expect(paste).toMatchObject({ focus: 'l', text: 'itemworld', caret: 4 });
    const after = new BlockTree(apply(tree.flat() as BlockRecord[], paste.ops));
    expect(after.children().map((entry) => [entry.id, entry.type, entry.text])).toEqual([
      ['one', 'paragraph', 'HelloA'],
      ['h', 'heading', 'Big'],
      ['l', 'list', 'itemworld'],
      ['two', 'paragraph', 'two'],
    ]);
    roundTrip(tree.flat() as BlockRecord[], paste.ops);
  });
  it('turns an empty paragraph into the first pasted block and leaves nothing deleted', () => {
    const tree = new BlockTree([block('e', 'F', PAGE_PARENT, { text: '' }), block('two', 'V')]);
    const blocks = [
      {
        type: 'heading' as const,
        text: 'Title',
        marks: [{ from: 0, to: 5, mark: 'italic' as const }],
        props: { level: 2 },
      },
      { type: 'paragraph' as const, text: 'Body', marks: [] },
    ];
    // A filter typed and not sent yet is gone with the paste.
    for (const typed of [undefined, { text: '', base: '' }]) {
      const paste = pasteBlocks(tree, 'e', { from: 0, to: 0 }, typed, blocks, ['b']);
      expect(paste.ops).toEqual([
        { op: 'text', id: 'e', set: 'Title', base: '', overlap: 'both' },
        { op: 'retype', id: 'e', type: 'heading', props: { level: 2 } },
        { op: 'text', id: 'e', format: { from: 0, to: 5, mark: 'italic', value: true } },
        { op: 'insert', id: 'b', type: 'paragraph', parent: PAGE_PARENT, after: 'e', text: 'Body' },
      ]);
      expect(paste).toMatchObject({ focus: 'b', text: 'Body', caret: 4 });
      const after = new BlockTree(apply(tree.flat() as BlockRecord[], paste.ops));
      expect(after.children().map((entry) => [entry.id, entry.type, entry.text])).toEqual([
        ['e', 'heading', 'Title'],
        ['b', 'paragraph', 'Body'],
        ['two', 'paragraph', 'two'],
      ]);
      roundTrip(tree.flat() as BlockRecord[], paste.ops);
    }
    const one = pasteBlocks(tree, 'e', { from: 0, to: 0 }, undefined, blocks.slice(0, 1), []);
    expect(one).toMatchObject({ focus: 'e', text: 'Title', caret: 5 });
  });
});

describe('the insert menu', () => {
  // The design system's catalog rows (browser-ui insertGroups), as the menu passes them.
  const catalog = [
    { id: 'text', label: 'Paragraph', shortcut: '/text' },
    { id: 'heading', label: 'Heading', shortcut: '##' },
    { id: 'table', label: 'Table', shortcut: '/table' },
    { id: 'todo', label: 'To-do', shortcut: '[]' },
    { id: 'quote', label: 'Quote', shortcut: '>' },
    { id: 'question', label: 'Question', shortcut: '/q' },
    { id: 'code', label: 'Code', shortcut: '```' },
    { id: 'someday', label: 'Something new', shortcut: '/new' },
  ];
  const shown = (query: string) => filterInsert(catalog, query).map((entry) => entry.id);
  it('filters as the person types, ranks exact shortcuts first, and leaves out unmakeable entries', () => {
    expect(shown('')).toEqual(['text', 'heading', 'table', 'todo', 'quote', 'question', 'code']);
    expect(shown('/ta')).toEqual(['table']);
    expect(shown('do')).toEqual(['todo']);
    expect(shown('/q')).toEqual(['question', 'quote']);
    expect(shown('/quo')).toEqual(['quote']);
    expect(shown('text')).toEqual(['text']);
    expect(shown('PARA')).toEqual(['text']);
    expect(shown('new')).toEqual([]);
    expect(shown('zz')).toEqual([]);
    // A visible name typed whole, hyphen and all, finds its entry (#6742).
    expect(shown('/To-do')).toEqual(['todo']);
    expect(shown('/to do')).toEqual(['todo']);
    expect(shown('/to-')).toEqual(['todo']);
  });
  it('finds every entry of the real catalog by its visible name, so Enter takes it (#6742)', () => {
    const real = insertGroups.flatMap((group) =>
      group.items.map(({ id, label, shortcut }) => ({ id, label, shortcut })),
    );
    const makeable = filterInsert(real, '');
    expect(makeable.length).toBeGreaterThan(5);
    for (const entry of makeable)
      expect(filterInsert(real, `/${entry.label}`)[0]?.id).toBe(entry.id);
  });
  it('finds the page’s own Whiteboard row, which the shared catalog does not have (#9466)', () => {
    const real = [
      ...insertGroups.flatMap(({ items }) =>
        items.map(({ id, label, shortcut }) => ({ id, label, shortcut })),
      ),
      WHITEBOARD,
    ];
    for (const typed of ['/board', '/white', 'whiteboard'])
      expect(filterInsert(real, typed)[0]?.id).toBe('whiteboard');
    expect(real.filter(({ id }) => id === 'whiteboard')).toHaveLength(1);
    expect(insertGroups.at(-1)!.name).toBe(WHITEBOARD.group);
  });
  it('maps each entry to the block it makes, and opens on / in an empty paragraph only', () => {
    expect(insertType('text')).toBe('paragraph');
    expect(() => insertType('someday')).toThrow('cannot make');
    expect(opensInsert('/', { type: 'paragraph', text: '' })).toBe(true);
    expect(opensInsert('/', { type: 'paragraph', text: 'a' })).toBe(false);
    expect(opensInsert('/', { type: 'heading', text: '' })).toBe(false);
    expect(opensInsert('a', { type: 'paragraph', text: '' })).toBe(false);
  });
});

describe('question authoring (#6194)', () => {
  const question = (props: Record<string, unknown>, text = 'Ship it?') =>
    block('q', 'V', PAGE_PARENT, { type: 'question', props, text });
  it('inserts a single choice with Other on, and its kind keeps Other on', () => {
    expect(insertType('question')).toBe('question');
    expect(newQuestionProps()).toEqual({ kind: 'single', choices: [], other: true });
    expect(editQuestion(question({ kind: 'single', other: true }), { kind: 'multiple' })).toEqual([
      { op: 'props', id: 'q', set: { kind: 'multiple' }, unset: [] },
    ]);
    expect(editQuestion(question({ kind: 'short' }), { kind: 'single' })).toEqual([
      { op: 'props', id: 'q', set: { kind: 'single', other: true }, unset: [] },
    ]);
    expect(editQuestion(question({ kind: 'single', other: true }), { kind: 'single' })).toEqual([]);
  });
  it('sends a title as one line merged on its base, and nothing when it is unchanged', () => {
    expect(editQuestion(question({}), { title: 'Ship\n it today?' })).toEqual([
      { op: 'text', id: 'q', set: 'Ship it today?', base: 'Ship it?', overlap: 'both' },
    ]);
    expect(editQuestion(question({}), { title: 'Ship it?' })).toEqual([]);
    expect(editQuestion(block('p', 'V'), { title: 'x' })).toEqual([]);
  });
  it('sends a description with its lines, and nothing the validator would refuse (#7436)', () => {
    expect(editQuestion(question({}), { description: ' CI is green.\nGrid waits. ' })).toEqual([
      { op: 'props', id: 'q', set: { description: 'CI is green.\nGrid waits.' }, unset: [] },
    ]);
    const described = question({ description: 'Why.' });
    // A description is never blanked or removed, and an unchanged or oversized one is not sent.
    expect(editQuestion(described, { description: ' \n ' })).toEqual([]);
    expect(editQuestion(described, { description: 'Why.' })).toEqual([]);
    expect(editQuestion(described, { description: '題'.repeat(667) })).toEqual([]);
    expect(editQuestion(described, { description: '題'.repeat(666) })).toHaveLength(1);
    // A title may not grow past its bound; a longer one from before it can still be shortened.
    const limit = '題'.repeat(QUESTION_TITLE_POINTS);
    expect(editQuestion(question({}), { title: `${limit}題` })).toEqual([]);
    expect(editQuestion(question({}), { title: limit })).toHaveLength(1);
    expect(editQuestion(question({}, `${limit}題題`), { title: `${limit}題` })).toHaveLength(1);
  });
  it('names what the serve would refuse for a question, so the page sends none of it (#7436)', () => {
    const old = question({ kind: 'single' });
    const first = editQuestion(old, { description: 'Why.' });
    const described = applyOps([old], first)[0]!;
    // ⌘Z of a first description would remove it; ⌘Z of a later edit only puts the earlier one back.
    const undo = inverseOps(new BlockTree([old]), first);
    expect(questionRefusal(new BlockTree([described]), undo)).toBe('description-kept');
    const edit = editQuestion(described, { description: 'Because.' });
    const edited = new BlockTree(applyOps([described], edit));
    expect(questionRefusal(edited, inverseOps(new BlockTree([described]), edit))).toBeUndefined();
    expect(
      questionRefusal(edited, [{ op: 'props', id: 'q', set: { description: ' ' }, unset: [] }]),
    ).toBe('description-kept');
    // A copy of a question from before descriptions gets its title as an edit, which the serve
    // takes; a new question with a title and no description it does not (#8835).
    const copy = (record: typeof old) =>
      questionRefusal(
        new BlockTree([record]),
        duplicateBlock(new BlockTree([record]), 'q', () => 'copy'),
      );
    expect(copy(old)).toBeUndefined();
    const copied = duplicateBlock(new BlockTree([old]), 'q', () => 'copy');
    expect(copied).toMatchObject([
      { op: 'insert', id: 'copy', type: 'question', props: { kind: 'single' } },
      { op: 'text', id: 'copy', set: 'Ship it?', base: '' },
    ]);
    expect(copied[0]).not.toHaveProperty('text');
    expect(applyOps([old], copied).find(({ id }) => id === 'copy')?.text).toBe('Ship it?');
    expect(
      questionRefusal(new BlockTree([old]), [{ ...copied[0], text: 'Ship it?' } as BlockOp]),
    ).toBe('undescribed');
    expect(copy(described)).toBeUndefined();
    // A copy of a question asked again starts over at its first round (#7452).
    const asked = question({
      kind: 'single',
      description: 'Why.',
      round: 2,
      rounds: [{ round: 1, title: 'Ship it?', kind: 'single' }],
    });
    const [insert] = duplicateBlock(new BlockTree([asked]), 'q', () => 'copy');
    expect(insert).toMatchObject({ op: 'insert', props: { kind: 'single', description: 'Why.' } });
    expect(insert && 'props' in insert && insert.props).not.toHaveProperty('round');
    expect(insert && 'props' in insert && insert.props).not.toHaveProperty('rounds');
    expect(copy(question({ kind: 'single' }, ''))).toBeUndefined();
    // A title may not be made longer past its limit, in a copy or by a step taken back.
    const limit = '題'.repeat(QUESTION_TITLE_POINTS);
    const long = question({ description: 'Why.' }, `${limit}題題`);
    expect(copy(long)).toBe('title-long');
    const title = (set: string) =>
      questionRefusal(new BlockTree([described]), [{ op: 'text', id: 'q', set, base: 'Ship it?' }]);
    expect(title(`${limit}題`)).toBe('title-long');
    expect(title(limit)).toBeUndefined();
    expect(
      questionRefusal(new BlockTree([long]), [
        { op: 'text', id: 'q', set: `${limit}題`, base: `${limit}題題` },
      ]),
    ).toBeUndefined();
    // Any other block is not a question's business.
    expect(
      questionRefusal(new BlockTree([block('p', 'V')]), [
        { op: 'props', id: 'p', set: {}, unset: ['description'] },
      ]),
    ).toBeUndefined();
  });
  it('keeps choices within the validator: non-empty, inert, bounded', () => {
    const now = question({ choices: ['Yes'] });
    expect(editQuestion(now, { choices: [' Yes ', '', 'No\u0007'] })).toEqual([
      { op: 'props', id: 'q', set: { choices: ['Yes', 'No'] }, unset: [] },
    ]);
    expect(editQuestion(now, { choices: ['Yes', '  '] })).toEqual([]);
    const many = Array.from({ length: 25 }, (_, n) => `c${n}`);
    const [op] = editQuestion(now, { choices: many });
    expect(op?.op === 'props' && op.set.choices).toHaveLength(QUESTION_CHOICES);
    const long = questionChoice('界'.repeat(200));
    expect(new TextEncoder().encode(long).length).toBeLessThanOrEqual(QUESTION_CHOICE_BYTES);
    expect(long).toBe('界'.repeat(85));
  });
  it('undoes an edit back to the props and title it had', () => {
    const was = question({ kind: 'single', other: true, choices: ['A'] });
    const before = new BlockTree([was]);
    for (const edit of [
      { kind: 'short' as const },
      { choices: ['A', 'B'] },
      { title: 'New' },
      { description: 'Why.' },
    ]) {
      const ops = editQuestion(was, edit);
      expect(ops).toHaveLength(1);
      const back = applyOps(applyOps([was], ops), inverseOps(before, ops))[0]!;
      expect(back.props).toEqual(was.props);
      expect(back.text).toBe(was.text);
    }
  });
});

describe('the drop target', () => {
  // one 0-40, box 40-240 (in-a 60-100, in-b 100-140), two 240-280.
  const tree = new BlockTree([
    block('one', 'F'),
    card('box', 'V'),
    block('in-a', 'V', 'box'),
    block('in-b', 'k', 'box'),
    block('two', 'k'),
  ]);
  const boxes = [
    { id: 'one', top: 0, bottom: 40 },
    { id: 'box', top: 40, bottom: 240 },
    { id: 'in-a', top: 60, bottom: 100 },
    { id: 'in-b', top: 100, bottom: 140 },
    { id: 'two', top: 240, bottom: 280 },
  ];
  it('drops before or after a block by its half, and past the last at the end', () => {
    expect(dropTarget(tree, boxes, 5, 'two')).toEqual({
      parent: PAGE_PARENT,
      index: 0,
      lineBefore: 'one',
    });
    expect(dropTarget(tree, boxes, 30, 'two')).toEqual({
      parent: PAGE_PARENT,
      index: 1,
      lineBefore: 'box',
    });
    expect(dropTarget(tree, boxes, 500, 'one')).toEqual({ parent: PAGE_PARENT, index: 3 });
  });
  it('drops into a card over its middle, beside it near its edges', () => {
    expect(dropTarget(tree, boxes, 70, 'two')).toEqual({
      parent: 'box',
      index: 0,
      lineBefore: 'in-a',
      into: 'box',
    });
    expect(dropTarget(tree, boxes, 180, 'two')).toEqual({ parent: 'box', index: 2, into: 'box' });
    expect(dropTarget(tree, boxes, 45, 'two')).toEqual({
      parent: PAGE_PARENT,
      index: 1,
      lineBefore: 'box',
    });
    expect(dropTarget(tree, boxes, 235, 'two')).toEqual({
      parent: PAGE_PARENT,
      index: 2,
      lineBefore: 'two',
    });
    // The drop moves the block where the line showed.
    const drop = dropTarget(tree, boxes, 70, 'two');
    expect(
      ids(
        new BlockTree(apply(tree.flat(), moveBlock(tree, 'two', drop.parent, drop.index))).children(
          'box',
        ),
      ),
    ).toEqual(['two', 'in-a', 'in-b']);
  });
  it('an archived topic takes no block: a drop lands beside it (#9479)', () => {
    const page = (archived?: object) =>
      new BlockTree([
        block('one', 'a'),
        block('topic', 'b', PAGE_PARENT, { type: 'topic', props: archived ? { archived } : {} }),
      ]);
    const at = [
      { id: 'one', top: 0, bottom: 20 },
      { id: 'topic', top: 20, bottom: 60 },
    ];
    expect(dropTarget(page(), at, 45, 'one')).toMatchObject({ into: 'topic' });
    const closed = page({ at: 1, by: 'Ben' });
    expect(dropTarget(closed, at, 45, 'one')).toEqual({ parent: PAGE_PARENT, index: 2 });
    expect(() => moveBlock(closed, 'one', 'topic', 0)).toThrow('archived');
    expect(() => insertBlock(closed, { id: 'new', type: 'paragraph', parent: 'topic' })).toThrow(
      'archived',
    );
  });
  it('a card never takes itself, and a dragged card never drops into a card', () => {
    const withCard = new BlockTree([...tree.flat(), card('other', 'z')]);
    const more = [...boxes, { id: 'other', top: 280, bottom: 320 }];
    expect(dropTarget(withCard, more, 180, 'other')).toEqual({
      parent: PAGE_PARENT,
      index: 2,
      lineBefore: 'two',
    });
    expect(dropTarget(tree, boxes, 140, 'box')).toEqual({
      parent: PAGE_PARENT,
      index: 2,
      lineBefore: 'two',
    });
  });
});

describe('the tree from a fold projection', () => {
  it('reads the blocks root: parent and pos order, tombstones hidden, rows with their table', () => {
    // The shape the fold projects: rich text as `{s, marks}`, `deleted` as the time of the delete.
    const rich = (s: string) => ({ s, marks: [] });
    const { tree, unreadable } = blockTree({
      b: { type: 'paragraph', parent: 'root', pos: 'k', props: {}, text: rich('second') },
      a: { type: 'heading', parent: 'root', pos: 'F', props: { level: 2 }, text: rich('first') },
      gone: {
        type: 'paragraph',
        parent: 'root',
        pos: 'V',
        props: {},
        text: rich('x'),
        deleted: 1_794_000_000_000,
      },
      box: { type: 'card', parent: 'root', pos: 'z', props: {} },
      inner: { type: 'todo', parent: 'box', pos: 'V', props: { checked: false }, text: rich('do') },
      table: {
        type: 'table',
        parent: 'root',
        pos: 'zz',
        props: { columns: [{ id: 'c1', name: 'Name' }] },
      },
      r1: { type: 'row', parent: 'table', pos: 'V', props: {}, cells: { c1: rich('Ada') } },
    });
    expect(unreadable).toEqual([]);
    expect(ids(tree.flat())).toEqual(['a', 'b', 'box', 'inner', 'table']);
    expect(tree.get('a')).toEqual({
      id: 'a',
      type: 'heading',
      parent: PAGE_PARENT,
      pos: 'F',
      props: { level: 2 },
      text: 'first',
      deleted: false,
    });
    expect(tree.get('gone')?.deleted).toBe(true);
    expect(ids(tree.rows('table'))).toEqual(['r1']);
    expect(tree.rows('table')[0]!.cells).toEqual({ c1: 'Ada' });
  });
  it('names entries of a type it does not draw and still draws what is under them', () => {
    const { tree, unreadable } = blockTree({
      future: { type: 'hologram', parent: 'root', pos: 'F', props: {} },
      child: {
        type: 'paragraph',
        parent: 'future',
        pos: 'V',
        props: {},
        text: { s: 'kept', marks: [] },
      },
    });
    expect(unreadable).toEqual(['future']);
    expect(ids(tree.flat())).toEqual(['child']);
  });
});

describe('list numbering and indent (#6005)', () => {
  const item = (id: string, pos: string, style: string, indent = 0) =>
    block(id, pos, PAGE_PARENT, {
      type: 'list',
      props: { style, ...(indent && { indent }) },
    });
  it('numbers each run at its indent; deeper items do not end it, other blocks do', () => {
    const tree = new BlockTree([
      item('a', 'a1', 'number'),
      item('b', 'a2', 'number'),
      item('b1', 'a3', 'number', 1),
      item('b2', 'a4', 'number', 1),
      item('c', 'a5', 'number'),
      item('d', 'a6', 'bullet'),
      item('e', 'a7', 'number'),
      block('p', 'a8'),
      item('f', 'a9', 'number'),
    ]);
    const numbers = listNumbers(tree.children());
    expect(['a', 'b', 'b1', 'b2', 'c', 'e', 'f'].map((id) => numbers.get(id))).toEqual([
      1, 2, 1, 2, 3, 1, 1,
    ]);
  });
  it('Tab and Shift+Tab move the indent one step within 0..2, and undo puts it back', () => {
    const tree = new BlockTree([item('a', 'a1', 'bullet', 2), block('p', 'a2')]);
    expect(indentBlock(tree, 'a', 1)).toEqual([]);
    expect(indentBlock(tree, 'p', 1)).toEqual([]);
    const out = indentBlock(tree, 'a', -1);
    expect(out).toEqual([{ op: 'props', id: 'a', set: { indent: 1 }, unset: [] }]);
    const back = applyOps(applyOps(tree.flat(), out), inverseOps(tree, out));
    expect(back.find((b) => b.id === 'a')!.props).toEqual({ style: 'bullet', indent: 2 });
    const flat = new BlockTree([item('z', 'a1', 'bullet', 1)]);
    expect(indentBlock(flat, 'z', -1)).toEqual([
      { op: 'props', id: 'z', set: {}, unset: ['indent'] },
    ]);
  });
});

describe('table rows and cells (#6005)', () => {
  const columns = [
    { id: 'a', name: 'Ticket' },
    { id: 'b', name: 'State' },
  ];
  const row = (id: string, pos: string, cells: Record<string, string>, table = 't') =>
    block(id, pos, table, { type: ROW_TYPE, text: undefined, cells });
  const table = (): BlockRecord[] => [
    block('one', 'V'),
    block('t', 'X', PAGE_PARENT, { type: 'table', text: undefined, props: { columns } }),
    row('r1', 'V', { a: '#1', b: 'open' }),
    row('r2', 'X', { a: '#2' }),
  ];
  const cells = (blocks: readonly BlockRecord[], id = 't') =>
    new BlockTree(blocks).rows(id).map((entry) => entry.cells);

  it('adds a row after another, first, or last, and refuses one the table does not hold', () => {
    const after = apply(table(), [addRow('t', 'r3', 'r1')]);
    expect(new BlockTree(after).rows('t').map((entry) => entry.id)).toEqual(['r1', 'r3', 'r2']);
    const last = apply(table(), [addRow('t', 'r3')]);
    expect(new BlockTree(last).rows('t').map((entry) => entry.id)).toEqual(['r1', 'r2', 'r3']);
    const first = apply(table(), [
      { op: 'table', id: 't', action: 'add-row', row: 'r3', after: null },
    ]);
    expect(new BlockTree(first).rows('t').map((entry) => entry.id)).toEqual(['r3', 'r1', 'r2']);
    expect(() => apply(table(), [addRow('t', 'r3', 'one')])).toThrow();
    expect(() => apply(table(), [addRow('one', 'r3')])).toThrow();
    expect(() =>
      apply(table(), [{ op: 'table', id: 't', action: 'add-row', row: 'r3', cells: { zzz: 'x' } }]),
    ).toThrow();
  });
  it('merges a cell from its base as text does, and only on a column the table has', () => {
    // Another writer changed the cell after this tab read "open": both edits are kept.
    const theirs = apply(table(), [
      { op: 'table', id: 't', action: 'set-cell', row: 'r1', column: 'b', text: 'open now' },
    ]);
    const merged = apply(theirs, [
      {
        op: 'table',
        id: 't',
        action: 'set-cell',
        row: 'r1',
        column: 'b',
        text: 'Open',
        base: 'open',
        overlap: 'both',
      },
    ]);
    expect(cells(merged)[0]!.b).toBe('Open now');
    expect(() =>
      apply(table(), [
        { op: 'table', id: 't', action: 'set-cell', row: 'r1', column: 'zzz', text: 'x' },
      ]),
    ).toThrow();
    expect(() =>
      apply(table(), [
        { op: 'table', id: 't', action: 'set-cell', row: 'one', column: 'a', text: 'x' },
      ]),
    ).toThrow();
  });
  it('undoes an added row, a removed row and a cell edit', () => {
    roundTrip(table(), [addRow('t', 'r3', 'r2')]);
    roundTrip(table(), [{ op: 'table', id: 't', action: 'remove-row', row: 'r1' }]);
    roundTrip(table(), [
      {
        op: 'table',
        id: 't',
        action: 'set-cell',
        row: 'r1',
        column: 'b',
        text: 'done',
        base: 'open',
        overlap: 'both',
      },
    ]);
  });
  it('duplicates a table with copies of its rows, alone or in a card', () => {
    let next = 0;
    const id = () => `copy-${++next}`;
    const ops = duplicateBlock(new BlockTree(table()), 't', id);
    const after = apply(table(), ops);
    const tree = new BlockTree(after);
    expect(ids(tree.children())).toEqual(['one', 't', 'copy-1']);
    expect(tree.get('copy-1')!.props).toEqual({ columns });
    expect(tree.rows('copy-1').map((entry) => entry.id)).toEqual(['copy-2', 'copy-3']);
    expect(cells(after, 'copy-1')).toEqual(cells(after, 't'));
    // The copy's rows leave with it on undo: the table goes, and a row is drawn only by its table.
    expect(inverseOps(new BlockTree(table()), ops)).toEqual([{ op: 'delete', id: 'copy-1' }]);
    const undone = new BlockTree(apply(after, inverseOps(new BlockTree(table()), ops)));
    expect(ids(undone.children())).toEqual(['one', 't']);
    expect(undone.rows('copy-1')).toEqual([]);
    const boxed = [
      card('box', 'V'),
      block('t', 'V', 'box', { type: 'table', text: undefined, props: { columns } }),
      row('r1', 'V', { a: '#1' }),
    ];
    const copied = apply(boxed, duplicateBlock(new BlockTree(boxed), 'box', id));
    const inner = new BlockTree(copied).children('copy-4')[0]!;
    expect(cells(copied, inner.id)).toEqual([{ a: '#1' }]);
  });

  describe('columns', () => {
    const three = (): BlockRecord[] =>
      table().map((entry) =>
        entry.id === 't'
          ? {
              ...entry,
              props: {
                columns: [...columns, { id: 'c', name: 'Note', width: 'narrow', hideNarrow: true }],
              },
            }
          : entry,
      );
    const names = (blocks: readonly BlockRecord[]) =>
      tableColumns(blocks.find((entry) => entry.id === 't')!.props).map((c) => c.id);
    const edit = (value: TableColumnEdit): BlockOp => ({ op: 'table', id: 't', ...value });

    it('adds, renames, moves and removes a column as the serve does', () => {
      const column = { id: 'n', name: 'Owner' };
      expect(names(apply(three(), [edit({ action: 'add-column', column, after: 'a' })]))).toEqual([
        'a',
        'n',
        'b',
        'c',
      ]);
      expect(names(apply(three(), [edit({ action: 'add-column', column })]))).toEqual([
        'a',
        'b',
        'c',
        'n',
      ]);
      expect(names(apply(three(), [edit({ action: 'add-column', column, after: null })]))).toEqual([
        'n',
        'a',
        'b',
        'c',
      ]);
      expect(
        names(apply(three(), [edit({ action: 'move-column', column: 'c', after: null })])),
      ).toEqual(['c', 'a', 'b']);
      expect(
        names(apply(three(), [edit({ action: 'move-column', column: 'a', after: 'b' })])),
      ).toEqual(['b', 'a', 'c']);
      expect(names(apply(three(), [edit({ action: 'remove-column', column: 'b' })]))).toEqual([
        'a',
        'c',
      ]);
      const renamed = apply(three(), [edit({ action: 'rename-column', column: 'b', name: 'Now' })]);
      expect(tableColumns(renamed.find((entry) => entry.id === 't')!.props)[1]).toEqual({
        id: 'b',
        name: 'Now',
      });
      // A removed column's cells stay on the rows, so undo brings them back.
      expect(cells(apply(three(), [edit({ action: 'remove-column', column: 'b' })]))).toEqual(
        cells(three()),
      );
      expect(() => apply(three(), [edit({ action: 'remove-column', column: 'zzz' })])).toThrow();
      expect(() => apply(three(), [edit({ action: 'add-column', column: columns[0]! })])).toThrow();
      // The serve's column ID rule: a UUID is too long, a new column's ID is not.
      const uuid = { id: crypto.randomUUID(), name: 'Owner' };
      expect(() => apply(three(), [edit({ action: 'add-column', column: uuid })])).toThrow();
      expect(isColumnId(newColumnId())).toBe(true);
      expect(isColumnId(uuid.id)).toBe(false);
      expect(() =>
        apply(three(), [edit({ action: 'move-column', column: 'a', after: 'zzz' })]),
      ).toThrow();
    });

    it('undoes each column edit, keeping the column where it was and as it was', () => {
      roundTrip(three(), [edit({ action: 'add-column', column: { id: 'n', name: 'Owner' } })]);
      roundTrip(three(), [edit({ action: 'rename-column', column: 'b', name: 'Now' })]);
      roundTrip(three(), [edit({ action: 'move-column', column: 'c', after: null })]);
      roundTrip(three(), [edit({ action: 'move-column', column: 'a', after: 'c' })]);
      // The removed column comes back with its width and phone rule, between the same neighbours.
      roundTrip(three(), [edit({ action: 'remove-column', column: 'b' })]);
      roundTrip(three(), [edit({ action: 'remove-column', column: 'c' })]);
      roundTrip(three(), [edit({ action: 'remove-column', column: 'a' })]);
    });
  });
});

it("a diagram's source is never joined with prose by Backspace, either way (#6746)", () => {
  const diagram = block('d', 'W', PAGE_PARENT, { type: 'diagram', text: 'flowchart LR' });
  const tree = new BlockTree([block('a', 'V'), diagram, block('b', 'X')]);
  expect(joinTarget(tree, 'd')).toBeUndefined();
  expect(joinTarget(tree, 'b')).toBeUndefined();
  expect(joinTarget(new BlockTree([block('a', 'V'), block('b', 'X')]), 'b')?.id).toBe('a');
});
