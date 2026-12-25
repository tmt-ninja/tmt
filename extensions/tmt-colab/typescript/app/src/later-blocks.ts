import { useCallback, useEffect, useLayoutEffect, useRef, useState, startTransition } from 'react';
import { flushSync } from 'react-dom';
import type { BlockTree } from './block-tree.js';
import { PAGE_PARENT } from './block-model.js';
import { leftPages } from './left-pages.js';

/** Where a page's own blocks stood, in the document's coordinates. */
export type BlockPlaces = ReadonlyMap<string, readonly [top: number, bottom: number]>;

/** A page this short is drawn in one go. */
const WHOLE = 60;
/** Blocks added in one piece of work. */
const STEP = 24;

let complete: (() => void) | undefined;
/** Draws what is still to come, at once: before a jump, a search or a selection of everything. */
export const completePage = () => complete?.();

/** Reads where the blocks of the shown page stand. Undefined while some are still to come. */
export function blockPlaces(): BlockPlaces | undefined {
  const body = document.querySelector('.tmt-block-doc-body');
  if (!body || body.querySelector(':scope > .tmt-block-later')) return undefined;
  const places = new Map<string, readonly [number, number]>();
  for (const block of body.querySelectorAll<HTMLElement>(':scope > [data-block-id]')) {
    const { top, bottom } = block.getBoundingClientRect();
    places.set(block.dataset.blockId!, [top + scrollY, bottom + scrollY]);
  }
  return places;
}

/** Room for a block nobody has drawn yet: its lines at the width of a page's text. */
const guess = (text: string) => 18 + 24 * Math.max(1, Math.ceil(text.length / 95));

export interface LaterBlocks {
  has(id: string): boolean;
  /** The room of a run of blocks still to come, from the block before it to the one after it. */
  room(run: readonly string[], before: string | undefined, after: string | undefined): number;
}

/**
 * The blocks near the window are drawn first and the others right after, in small pieces (#9038).
 * The same component draws a block in either phase. Until its turn a run of blocks is room only.
 */
export function useLaterBlocks(
  tree: BlockTree,
  pageId: string | undefined,
  whole: boolean,
): LaterBlocks {
  const places = useRef<BlockPlaces>(undefined);
  const latest = useRef(tree);
  latest.current = tree;
  const [later, setLater] = useState<ReadonlySet<string>>(() => {
    const ids = tree.children(PAGE_PARENT).map(({ id }) => id);
    if (whole || !pageId || ids.length <= WHOLE) return new Set();
    const left = leftPages.back(pageId);
    places.current = left?.blocks;
    const from = (left?.depth ?? 0) - innerHeight / 2;
    const to = (left?.depth ?? 0) + innerHeight * 1.5;
    if (left?.blocks)
      return new Set(
        ids.filter((id) => {
          const place = left.blocks!.get(id);
          return place && (place[1] < from || place[0] > to);
        }),
      );
    // Without the places of before only a page that opens at its top knows its window.
    if (left?.depth) return new Set();
    let at = 0;
    return new Set(ids.filter((id) => (at += guess(tree.get(id)?.text ?? '')) > to));
  });
  const waits = useRef(later);
  waits.current = later;

  const near = useCallback(() => {
    // What the window reaches now, and as much again on both sides, before the next frame.
    const reached = new Set<string>();
    for (const room of document.querySelectorAll<HTMLElement>('.tmt-block-later')) {
      const { top, bottom } = room.getBoundingClientRect();
      if (bottom < -innerHeight || top > 2 * innerHeight) continue;
      const run = room.dataset.run!.split(' ');
      const share = (bottom - top) / run.length;
      run.forEach((id, n) => {
        const at = top + n * share;
        if (at > -innerHeight - share && at < 2 * innerHeight) reached.add(id);
      });
    }
    if (reached.size)
      flushSync(() => setLater((all) => new Set([...all].filter((id) => !reached.has(id)))));
  }, []);

  const open = later.size > 0;
  useLayoutEffect(() => {
    if (!open) return;
    const all = () => waits.current.size && flushSync(() => setLater(new Set()));
    complete = all;
    const key = (event: KeyboardEvent) => {
      // Find, select all, and the keys that travel over the page.
      if (event.metaKey || event.ctrlKey || /^(End|Home|Page|Arrow|Tab)/.test(event.key)) all();
    };
    addEventListener('keydown', key, true);
    addEventListener('scroll', near, { passive: true });
    return () => {
      if (complete === all) complete = undefined;
      removeEventListener('keydown', key, true);
      removeEventListener('scroll', near);
    };
  }, [open, near]);

  // One piece, a frame, the next piece: below the window first, then above it.
  useEffect(() => {
    if (!later.size) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const frame = requestAnimationFrame(() => {
      timer = setTimeout(() => {
        const ids = latest.current.children(PAGE_PARENT).map(({ id }) => id);
        const drawn = ids.findIndex((id) => !later.has(id));
        const below = ids.slice(Math.max(0, drawn)).filter((id) => later.has(id));
        const above = ids.slice(0, Math.max(0, drawn)).filter((id) => later.has(id));
        const next = new Set(below.length ? below.slice(0, STEP) : above.slice(-STEP));
        startTransition(() =>
          // Blocks that are gone from the page leave with the first piece.
          setLater((all) => new Set(next.size ? [...all].filter((id) => !next.has(id)) : [])),
        );
      });
    });
    return () => {
      cancelAnimationFrame(frame);
      clearTimeout(timer);
    };
  }, [later]);

  return {
    has: (id) => later.has(id),
    room: (run, before, after) => {
      const known = places.current;
      const top = before ? known?.get(before)?.[1] : known?.get(run[0]!)?.[0];
      const bottom = after ? known?.get(after)?.[0] : known?.get(run.at(-1)!)?.[1];
      if (top !== undefined && bottom !== undefined && bottom > top) return bottom - top;
      return run.reduce((sum, id) => sum + guess(tree.get(id)?.text ?? ''), 0);
    },
  };
}
