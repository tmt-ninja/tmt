import { applyOps, type BoardOp, type Item, type Items } from '../src/board/record.js';

// The serve's rules for a change, for tests of the browser's side. `board-record.test.ts` runs them
// over the cases of `board-v1.json`, as the Go tests do, so that no test here leans on a serve that
// takes more than the real one.

export class Refused extends Error {
  constructor(readonly code: string) {
    super(code);
  }
}
const need = (ok: boolean) => {
  if (!ok) throw new Refused('COLAB_INVALID');
};
const wholes = (value: unknown, least: number) =>
  Array.isArray(value) && value.every((part) => Number.isInteger(part) && part >= least);
const field = (key: string, value: unknown) => {
  need(!['by', 'guest', 'around', 'over', 'near'].includes(key));
  if (value === null) return; // takes the field away
  if (key === 'angle') need(wholes([value], 1) && (value as number) < 360);
  if (key === 'at') {
    const at = value as number[];
    need(wholes(at, -1e7) && at.length === 4 && wholes(at.slice(2), 0));
  }
  if (key === 'line') {
    const { length } = value as number[];
    need(wholes(value, -2e7) && length >= 4 && length % 2 === 0);
  }
  if (key === 'order') {
    const order = String(value);
    const size =
      order >= 'a' ? order.charCodeAt(0) - 95 : order >= 'A' ? 92 - order.charCodeAt(0) : 999;
    need(/^[A-Za-z0-9]{1,128}$/.test(order) && order.length >= size);
    need(order.length === size || !order.endsWith('0'));
    need(order !== `A${'0'.repeat(26)}`);
  }
  if (['kind', 'color', 'shape'].includes(key))
    need(typeof value === 'string' && value.length > 0 && value.length <= 32);
};
const whole = (id: string, item: Item) => {
  need(item.id === id && typeof item.kind === 'string');
  const joined = ['arrow', 'line'].includes(item.kind) && item.from && item.to;
  need(item.at !== undefined || Boolean(joined));
  if (new TextEncoder().encode(JSON.stringify(item)).length > 32 * 1024)
    throw new Refused('COLAB_CAPACITY');
};

const DIGITS = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz';
/** An order after every other one, for the small orders that tests use. */
const onTop = (items: Items) => {
  const top = [...items.values()]
    .map(({ order }) => order as string)
    .reduce((a, b) => (a > b ? a : b), '');
  if (!top) return 'a0';
  const next = DIGITS[DIGITS.indexOf(top[1]!) + 1];
  return next ? `a${next}` : 'b00';
};

export interface Taken {
  readonly items: Items;
  readonly gone: Items;
  /** What the serve tells everyone. */
  readonly applied: BoardOp[];
}

export function takeOps(
  before: Items,
  trash: Items,
  ops: readonly BoardOp[],
  by: { name?: string; guest?: boolean } = {},
): Taken {
  need(ops.length > 0 && ops.length <= 15_000);
  let items = before;
  const gone = new Map(trash);
  const applied: BoardOp[] = [];
  for (const op of ops) {
    need(['put', 'set', 'delete', 'restore'].filter((kind) => kind in op).length === 1);
    const { id } = op;
    const old = items.get(id);
    let made: BoardOp | undefined;
    if ('delete' in op) {
      if (old) gone.set(id, old);
      made = old && op;
    } else if ('restore' in op) {
      const back = gone.get(id);
      if (!old && back) {
        made = { id, put: back };
        gone.delete(id);
      }
    } else if ('put' in op) {
      // Only restore brings a deleted item back.
      if (!old && gone.has(id)) continue;
      for (const [key, value] of Object.entries(op.put)) field(key, value);
      const author = old ? old.by : by.name;
      const item = {
        ...op.put,
        order: op.put.order ?? onTop(items),
        ...(author !== undefined && { by: author }),
        ...((old?.guest || by.guest) && { guest: true }),
      };
      whole(id, item);
      made = { id, put: item };
    } else {
      need(!('id' in op.set) && !('kind' in op.set));
      for (const [key, value] of Object.entries(op.set)) field(key, value);
      const set = Object.fromEntries(
        Object.entries(op.set).filter(
          ([key, value]) => old && JSON.stringify(old[key] ?? null) !== JSON.stringify(value),
        ),
      );
      if (old && Object.keys(set).length) {
        if (by.guest && !old.guest) set.guest = true;
        made = { id, set };
        whole(id, applyOps(items, [made]).get(id)!);
      }
    }
    if (!made) continue;
    items = applyOps(items, [made]);
    applied.push(made);
  }
  return { items, gone, applied };
}
