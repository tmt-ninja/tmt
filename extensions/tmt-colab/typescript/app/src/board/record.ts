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
  /** The agent that made it, and what takes it back. */
  readonly agent?: string;
  readonly undo?: readonly BoardOp[];
  /** The things in it that a person had drawn. */
  readonly others?: readonly string[];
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

/** What takes some changes of agents back on the board as it is now. What somebody changed since stays,
 * and so does what an arrow that stays holds on to. `trash` has what they removed. */
export function takeBack(
  items: Items,
  changes: readonly AppliedBoardChange[],
  trash: Items = new Map(),
): BoardOp[] {
  let now = items;
  const gone = new Map(trash);
  for (const { ops, undo = [] } of changes.toReversed()) {
    const made = new Map<string, BoardOp>(ops.map((op) => [op.id, op]));
    const untouched = (id: string) => {
      const [item, op] = [now.get(id), made.get(id)];
      return !!item && !!op && 'put' in op && same(sorted(item), sorted(op.put));
    };
    const goes = new Set(undo.flatMap((op) => ('delete' in op && untouched(op.id) ? [op.id] : [])));
    const step = undo.flatMap((op): BoardOp[] => {
      if ('delete' in op) return [];
      if ('restore' in op) return [op];
      if ('put' in op) return untouched(op.id) ? [op] : [];
      const [item, change] = [now.get(op.id), made.get(op.id)];
      const set =
        item && change && 'set' in change ? change.set : change && 'put' in change && change.put;
      if (!item || !set) return [];
      const fields = Object.entries(op.set).filter(([key]) =>
        same(item[key] ?? null, set[key] ?? null),
      );
      return fields.length ? [{ id: op.id, set: Object.fromEntries(fields) }] : [];
    });
    now = applyOps(now, step, gone);
    // One arrow that stays can keep another one, and that one its own ends.
    for (let count = -1; count !== goes.size;) {
      count = goes.size;
      for (const { id, from, to } of now.values())
        if (!goes.has(id)) for (const end of [from, to]) goes.delete(end as string);
    }
    for (const id of goes) gone.set(id, now.get(id)!);
    now = applyOps(
      now,
      [...goes].map((id) => ({ id, delete: true })),
    );
  }
  // Only what is different in the end: a thing that came and went in between is no change.
  return changeOps(items, now, trash);
}
/** What lies over what is not a change to the thing: one that is drawn below it moves its order. */
const sorted = (item: Item) =>
  own(item)
    .filter(([key]) => key !== 'order')
    .toSorted(([one], [other]) => (one < other ? -1 : 1));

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
