// What a change does to a whiteboard (#9466). The serve decides the order and makes each change;
// the browser makes its own at once, on what it has, by the same rules. `board-v1.json` holds them
// as cases for Go and TypeScript.

export type Item = { readonly id: string; readonly kind: string } & Readonly<
  Record<string, unknown>
>;
export type Items = ReadonlyMap<string, Item>;
export type BoardOp =
  | { readonly id: string; readonly put: Item }
  | { readonly id: string; readonly set: Readonly<Record<string, unknown>> }
  | { readonly id: string; readonly delete: true }
  | { readonly id: string; readonly restore: true };
export interface AppliedBoardChange {
  readonly revision: number;
  readonly writer: string;
  readonly number: number;
  readonly ops: readonly BoardOp[];
}

const same = (one: unknown, other: unknown) => JSON.stringify(one) === JSON.stringify(other);
/** What the serve alone writes. */
const served = new Set(['by', 'guest']);

/** The board after some operations. One on an item that is not there does nothing: somebody deleted
 * it first. `trash` holds what this browser saw deleted, for `restore`. */
export function applyOps(items: Items, ops: readonly BoardOp[], trash: Items = new Map()): Items {
  const next = new Map(items);
  const gone = new Map(trash);
  for (const op of ops) {
    const old = next.get(op.id);
    if ('delete' in op) {
      if (old) gone.set(op.id, old);
      next.delete(op.id);
    } else if ('restore' in op) {
      const back = gone.get(op.id);
      if (!old && back) next.set(op.id, back);
      gone.delete(op.id);
    } else if ('put' in op) {
      // The serve sends an item that is back as a whole one, so a put is always drawn.
      next.set(op.id, op.put);
      gone.delete(op.id);
    } else if (old) {
      const item: Record<string, unknown> = { ...old };
      for (const [key, value] of Object.entries(op.set))
        if (value === null) delete item[key];
        else item[key] = value;
      next.set(op.id, item as Item);
    }
  }
  return next;
}

/** The operations that make `after` of `before`: whole new items, only the changed fields of the
 * others, and what is gone. An item in `trash` that is there again is brought back. */
export function changeOps(before: Items, after: Items, trash: Items = new Map()): BoardOp[] {
  const ops: BoardOp[] = [];
  for (const id of before.keys()) if (!after.has(id)) ops.push({ id, delete: true });
  for (const [id, item] of after) {
    let old = before.get(id);
    if (old === item) continue;
    if (!old && trash.has(id)) {
      ops.push({ id, restore: true });
      old = trash.get(id);
    }
    if (!old || old.kind !== item.kind) {
      ops.push({ id, put: Object.fromEntries(own(item)) as Item });
      continue;
    }
    const set: Record<string, unknown> = {};
    for (const [key, value] of own(item)) if (!same(old[key], value)) set[key] = value;
    for (const [key] of own(old)) if (item[key] === undefined) set[key] = null;
    if (Object.keys(set).length) ops.push({ id, set });
  }
  return ops;
}
const own = (item: Item) =>
  Object.entries(item).filter(([key, value]) => !served.has(key) && value !== undefined);

/** One item after two people changed it at once: what `mine` changed since `base`, over `theirs`. */
export function mergeItem(base: Item, mine: Item, theirs: Item): Item {
  const merged: Record<string, unknown> = { ...theirs };
  for (const key of new Set([...Object.keys(base), ...Object.keys(mine)])) {
    if (served.has(key) || same(base[key], mine[key])) continue;
    if (mine[key] === undefined) delete merged[key];
    else merged[key] = mine[key];
  }
  return merged as Item;
}
