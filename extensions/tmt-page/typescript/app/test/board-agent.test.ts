import { expect, it } from 'vite-plus/test';
import {
  applyOps,
  takeBack,
  type AppliedBoardChange,
  type BoardOp,
  type Item,
  type Items,
} from '../src/board/record.js';

const box = (id: string, more: object = {}): Item => ({
  id,
  kind: 'box',
  at: [0, 0, 9, 9],
  ...more,
});
const board = (...items: Item[]): Items => new Map(items.map((item) => [item.id, item]));
const agent = (ops: readonly BoardOp[], undo: readonly BoardOp[]): AppliedBoardChange => ({
  revision: 2,
  writer: 'w',
  number: 1,
  agent: 'sol',
  ops,
  undo,
});
/** The serve names the author, and not always in the order of the fields. */
const by = (item: Item): Item => ({ by: 'sol', ...item });

const arrow = { id: 'ab', kind: 'arrow', from: 'a', to: 'b' };
const first = agent(
  [
    { id: 'a', set: { text: 'New' } },
    { id: 'b', put: by(box('b')) },
    { id: 'ab', put: by(arrow) },
  ],
  [
    { id: 'a', set: { text: null } },
    { id: 'b', delete: true },
    { id: 'ab', delete: true },
  ],
);
const second = agent([{ id: 'b', set: { color: 'red' } }], [{ id: 'b', set: { color: null } }]);
const start = board(box('a', { text: undefined }));
const drawn = applyOps(applyOps(start, first.ops), second.ops);
const after = (items: Items) => applyOps(items, takeBack(items, [first, second]));

it('takes back all that agents drew, the last first', () => {
  expect([...after(drawn).values()]).toEqual([box('a')]);
});

it('leaves what somebody changed since, and what they joined an arrow to', () => {
  const moved = applyOps(drawn, [{ id: 'b', set: { at: [5, 5, 9, 9] } }]);
  expect([...after(moved).keys()]).toEqual(['a', 'b']);
  const worded = applyOps(drawn, [{ id: 'a', set: { text: 'Mine' } }]);
  expect(after(worded).get('a')?.text).toBe('Mine');
  const mine = { id: 'mine', kind: 'arrow', from: 'b', to: 'a' };
  const joined = applyOps(drawn, [{ id: 'mine', put: mine }]);
  expect([...after(joined).keys()]).toEqual(['a', 'b', 'mine']);
});

it('says nothing of what is gone already, and brings back what an agent removed', () => {
  expect(takeBack(start, [first, second])).toEqual([]);
  const removed = agent([{ id: 'a', delete: true }], [{ id: 'a', restore: true }]);
  expect(takeBack(board(), [removed], board(box('a')))).toEqual([{ id: 'a', restore: true }]);
  expect(takeBack(board(), [removed])).toEqual([]); // the board has forgotten it
  expect(takeBack(start, [removed])).toEqual([]);
});

it('takes a thing back that an agent added or changed and then removed', () => {
  const added = agent([{ id: 'b', put: by(box('b')) }], [{ id: 'b', delete: true }]);
  const removed = agent([{ id: 'b', delete: true }], [{ id: 'b', restore: true }]);
  expect(takeBack(board(), [added, removed], board(by(box('b'))))).toEqual([]);
  const worded = agent([{ id: 'b', set: { text: 'New' } }], [{ id: 'b', set: { text: 'Mine' } }]);
  const trash = board(box('b', { text: 'New' }));
  const undo = takeBack(board(), [worded, removed], trash);
  expect(undo).toEqual([
    { id: 'b', restore: true },
    { id: 'b', set: { text: 'Mine' } },
  ]);
  expect(applyOps(board(), undo, trash).get('b')).toEqual(box('b', { text: 'Mine' }));
});

it('leaves an arrow that a person changed with both its ends', () => {
  const colored = applyOps(drawn, [{ id: 'ab', set: { color: 'red' } }]);
  expect([...after(colored).keys()]).toEqual(['a', 'b', 'ab']);
  expect(after(colored).get('a')?.text).toBeUndefined();
});

it('takes an arrow off what goes when an agent had joined it there', () => {
  const mine = { id: 'mine', kind: 'arrow', from: 'a', to: 'c' };
  const before = board(box('a'), box('c'), mine);
  const change = agent(
    [
      { id: 'b', put: by(box('b')) },
      { id: 'mine', set: { to: 'b' } },
    ],
    [
      { id: 'b', delete: true },
      { id: 'mine', set: { to: 'c' } },
    ],
  );
  const now = applyOps(before, change.ops);
  expect(applyOps(now, takeBack(now, [change]))).toEqual(before);
});
