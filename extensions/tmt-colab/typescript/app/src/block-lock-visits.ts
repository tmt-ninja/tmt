import type { BlockLock } from './edit-lock-layer.js';

/** A frame stays this long after its lock is gone, so a quick change does not blink. */
export const HOLD_MS = 1000;
/** Blocks released earlier than this leave although the agent went on elsewhere. */
export const TRAIL_MS = 10_000;

/** One agent at work on the page: the blocks it holds and those it just let go. Quick changes one
 * after another are one visit, so they read as one calm change (#8722). */
export interface Visit {
  readonly holder: BlockLock['holder'];
  /** Each block, and when its lock went away; `undefined` while it is locked. */
  readonly blocks: ReadonlyMap<string, number | undefined>;
}
export interface Left {
  readonly holder: BlockLock['holder'];
  readonly blocks: readonly string[];
}
export interface Step {
  readonly visits: ReadonlyMap<string, Visit>;
  readonly left: readonly Left[];
  /** When to look again though nothing changed. */
  readonly next?: number;
}

export function advance(
  visits: ReadonlyMap<string, Visit>,
  locks: readonly BlockLock[],
  now: number,
): Step {
  const result = new Map<string, Visit>();
  const left: Left[] = [];
  let next: number | undefined;
  for (const id of new Set([...visits.keys(), ...locks.map((lock) => lock.holder.id)])) {
    const old = visits.get(id);
    const mine = locks.filter((lock) => lock.holder.id === id);
    const locked = new Set(mine.flatMap((lock) => lock.blocks));
    const blocks = new Map<string, number | undefined>();
    for (const [block, since] of old?.blocks ?? [])
      blocks.set(block, locked.has(block) ? undefined : (since ?? now));
    for (const block of locked) blocks.set(block, undefined);
    const released = [...blocks].filter((row): row is [string, number] => row[1] !== undefined);
    const quiet = locked.size === 0 && released.every(([, since]) => now - since >= HOLD_MS);
    const leaving = quiet ? released : released.filter(([, since]) => now - since >= TRAIL_MS);
    const holder = mine[0]?.holder ?? old!.holder;
    if (leaving.length) {
      left.push({ holder, blocks: leaving.map(([block]) => block) });
      for (const [block] of leaving) blocks.delete(block);
    }
    if (!blocks.size) continue;
    result.set(id, { holder, blocks });
    for (const since of blocks.values())
      if (since !== undefined)
        next = Math.min(next ?? Infinity, since + (locked.size ? TRAIL_MS : HOLD_MS));
  }
  return { visits: result, left, next };
}
