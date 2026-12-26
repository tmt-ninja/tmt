import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vite-plus/test';
import { applyOps, changeOps, type BoardOp, type Item } from '../src/board/record.js';
import { Refused, takeOps } from './board-rules.js';

type Board = Record<string, Item>;
const { changes } = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/board-v1.json', import.meta.url), 'utf8'),
) as {
  changes: {
    name: string;
    board: Board;
    trash: Board;
    by: { name?: string; guest?: boolean };
    ops: BoardOp[];
    refused?: string;
    applied: BoardOp[];
    result: Board;
  }[];
};
const map = (board: Board) => new Map(Object.entries(board));
const taken = changes.filter(({ refused }) => !refused);

describe('the serve that the browser tests use', () => {
  it.each(changes)('$name', ({ board, trash, ops, by, refused, applied, result }) => {
    const take = () => takeOps(map(board), map(trash), ops, by);
    if (refused) {
      expect(take).toThrow(new Refused(refused));
      return;
    }
    const taken = take();
    expect(taken.applied).toEqual(applied);
    expect(Object.fromEntries(taken.items)).toEqual(result);
  });
});

describe('a stored change, drawn by a browser', () => {
  it.each(taken)('$name', ({ board, applied, result }) => {
    expect(Object.fromEntries(applyOps(map(board), applied))).toEqual(result);
  });
});

describe('what a browser sends for what a person did', () => {
  it.each(taken)('$name', ({ board, trash, result }) => {
    const ops = changeOps(map(board), map(result), map(trash));
    const made = Object.fromEntries(applyOps(map(board), ops, map(trash)));
    const bare = (items: Board) =>
      Object.fromEntries(
        Object.entries(items).map(([id, { by: _by, guest: _guest, ...item }]) => [id, item]),
      );
    expect(bare(made)).toEqual(bare(result));
    expect(JSON.stringify(ops)).not.toContain('"by"');
  });
  it('sends one field for a move, and nothing for no change', () => {
    const board = map(taken[0]!.board);
    const moved = new Map(board).set('a', { ...board.get('a')!, at: [1, 2, 100, 50] });
    expect(changeOps(board, moved)).toEqual([{ id: 'a', set: { at: [1, 2, 100, 50] } }]);
    expect(changeOps(board, new Map([...board].map(([id, item]) => [id, { ...item }])))).toEqual(
      [],
    );
  });
});
