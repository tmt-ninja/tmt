import type { BlockLock } from './edit-lock-layer.js';

/** A lock is shown once it lasts this long, and never before the last result had its time: a slow change
 * among quick ones does not turn the mark back and forth. A quicker change shows only its result. */
export const SHOW_MS = 1000;
/** A visit without a change stays this long after its lock, and who waits is told then. */
export const HOLD_MS = 1000;
export const UPDATED_MS = 3000;
export const FADE_MS = 300;

/** Each block that changed under a lock, and the locked block it belongs to: itself, the block it is
 * in, or for a new block the locked one it was put next to. */
export type Changed = Map<string, string>;

/** One agent on the page, from its first lock until its last mark has faded (#8818). */
export interface Visit {
  readonly key: string;
  readonly holder: BlockLock['holder'];
  readonly locked: ReadonlySet<string>;
  /** Since when a lock is held without a change let go. */
  readonly since: number;
  readonly state: 'hidden' | 'working' | 'updated' | 'leaving';
  /** The blocks the marks are drawn around. */
  readonly shown: ReadonlySet<string>;
  /** Of those, the ones that changed. */
  readonly touched: ReadonlySet<string>;
  /** When this state ends by itself. */
  readonly until?: number;
  /** The blocks it let go last, and when it counts as done; `undefined` once that was told. */
  readonly quiet?: { readonly at: number; readonly blocks: readonly string[] };
}
export interface Left {
  readonly holder: BlockLock['holder'];
  readonly blocks: readonly string[];
}
export interface Step {
  readonly visits: ReadonlyMap<string, Visit>;
  /** The agents that are done now. */
  readonly left: readonly Left[];
  /** When to look again though nothing changed. */
  readonly next?: number;
}

const NONE: ReadonlySet<string> = new Set();

/** Takes what it announces out of `changed`. */
export function advance(
  visits: ReadonlyMap<string, Visit>,
  locks: readonly BlockLock[],
  changed: Changed,
  now: number,
): Step {
  const result = new Map<string, Visit>();
  const left: Left[] = [];
  let next: number | undefined;
  for (const id of new Set([...visits.keys(), ...locks.map((lock) => lock.holder.id)])) {
    const mine = locks.filter((lock) => lock.holder.id === id);
    const locked = new Set(mine.flatMap((lock) => lock.blocks));
    let visit: Visit = visits.get(id) ?? {
      key: `${id}:${now}`,
      holder: mine[0]!.holder,
      locked: NONE,
      since: now,
      state: 'hidden',
      shown: NONE,
      touched: NONE,
    };
    const released = [...visit.locked].filter((block) => !locked.has(block));
    const fresh = [...changed]
      .filter(([, owner]) => released.includes(owner))
      .map(([block]) => block);
    for (const block of fresh) changed.delete(block);
    if (locked.size && (!visit.locked.size || fresh.length)) visit = { ...visit, since: now };
    if (locked.size) visit = { ...visit, quiet: undefined };
    else if (visit.locked.size)
      visit = { ...visit, quiet: { at: now + HOLD_MS, blocks: released } };
    if (fresh.length) {
      // The same region, in another colour. Quick changes one after another stay one mark.
      const before = visit.state === 'updated' ? visit : undefined;
      visit = {
        ...visit,
        state: 'updated',
        shown: new Set([...(before?.shown ?? []), ...released, ...fresh]),
        touched: new Set([...(before?.touched ?? []), ...fresh]),
        until: now + UPDATED_MS,
      };
    } else if (visit.state === 'working' && !locked.size && visit.locked.size)
      visit = { ...visit, until: now + HOLD_MS };
    visit = { ...visit, locked };
    const show =
      visit.state === 'updated'
        ? Math.max(visit.since + SHOW_MS, visit.until!)
        : visit.since + SHOW_MS;
    if (locked.size && now >= show)
      visit = { ...visit, state: 'working', shown: locked, touched: NONE, until: undefined };
    else if (visit.until !== undefined && now >= visit.until)
      visit =
        visit.state === 'leaving'
          ? { ...visit, state: 'hidden', shown: NONE, touched: NONE, until: undefined }
          : { ...visit, state: 'leaving', until: now + FADE_MS };
    if (visit.quiet && now >= visit.quiet.at) {
      left.push({ holder: visit.holder, blocks: visit.quiet.blocks });
      visit = { ...visit, quiet: undefined };
    }
    if (!locked.size && visit.state === 'hidden' && !visit.quiet) continue;
    result.set(id, visit);
    const later = locked.size && visit.state !== 'working' && show > now ? show : undefined;
    for (const at of [visit.until, visit.quiet?.at, later])
      if (at !== undefined) next = Math.min(next ?? Infinity, at);
  }
  return { visits: result, left, next };
}
