import {
  startTransition,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type RefObject,
} from 'react';
import { flushSync } from 'react-dom';
import {
  anchorNow,
  guessStep,
  measuredShare,
  nearBlocks,
  type BlockPlaces,
} from './block-places.js';
import type { BlockTree } from './block-tree.js';
import { PAGE_PARENT } from './block-model.js';
import { leftPages } from './left-pages.js';

/** Blocks added in one piece of work. */
const STEP = 24;

/** The page of blocks on the screen, for those who leave it, come back to it or look for a block. */
interface Shown {
  body(): HTMLElement | null;
  /** Its blocks in page order, drawn or not. */
  order(): readonly string[];
  /** Draws what is still to come, at once. */
  complete(): void;
  /** Draws the blocks around this one, at once. */
  drawNear(id: string): void;
  /** From a block's top to the next one's, measured or estimated. */
  step(id: string): number;
  /** What an earlier visit measured, for the blocks this one has not drawn. */
  known?: BlockPlaces;
}
let shown: Shown | undefined;

/** Draws what is still to come, at once: before a search or a selection of everything. */
export const completePage = () => shown?.complete();

/** The block of this ID under `root`, for a jump to it. One whose turn has not come is drawn first,
 * with the blocks around it, so that the jump lands on it and not on a room. */
export function blockNode(root: ParentNode | null | undefined, id: string): HTMLElement | null {
  const find = () => root?.querySelector<HTMLElement>(`[data-block-id="${CSS.escape(id)}"]`);
  const node = find();
  if (node || !root) return node ?? null;
  shown?.drawNear(id);
  return find() ?? null;
}

/** Where in the window a block of the page's own level will stand whose turn has not come. */
export function laterTop(id: string): number | undefined {
  const room = shown?.body()?.querySelector<HTMLElement>(`[data-run~="${CSS.escape(id)}"]`);
  if (!room) return undefined;
  const run = room.dataset.run!.split(' ');
  return run
    .slice(0, run.indexOf(id))
    .reduce((top, before) => top + shown!.step(before), room.getBoundingClientRect().top);
}

const bodyOf = (root: HTMLElement | null) =>
  root?.querySelector<HTMLElement>('.tmt-block-doc-body') ?? null;

const rows = (body: HTMLElement) =>
  [...body.children].filter(
    (node): node is HTMLElement => node instanceof HTMLElement && !!node.dataset.blockId,
  );

/** How the shown page of blocks is left. */
export function readPlaces(): BlockPlaces | undefined {
  const body = shown?.body();
  if (!body) return undefined;
  const order = shown!.order();
  const sizes = new Map(shown!.known?.sizes);
  let anchor: BlockPlaces['anchor'];
  let before: { id: string; top: number; bottom: number } | undefined;
  for (const node of body.children) {
    const id = (node as HTMLElement).dataset.blockId;
    const { top, bottom } = node.getBoundingClientRect();
    // Before a room, a block's step is what the visit before measured.
    if (!id) {
      if (node.classList.contains(LATER)) before = undefined;
      continue;
    }
    if (before) sizes.set(before.id, [top - before.top, before.bottom - before.top]);
    before = { id, top, bottom };
    if (!anchor && bottom > 0) anchor = { id, top };
  }
  if (before) sizes.set(before.id, [before.bottom - before.top, before.bottom - before.top]);
  return { order, sizes, anchor };
}

/** Puts the block that the page was left with back in its place in the window. */
export function placeBack(places: BlockPlaces): boolean {
  const body = shown?.body();
  if (!body) return false;
  const drawn = new Map(rows(body).map((node) => [node.dataset.blockId!, node]));
  const now = anchorNow(places, (id) => drawn.has(id));
  if (!now) return false;
  const delta = drawn.get(now.id)!.getBoundingClientRect().top - now.top;
  if (delta) scrollBy({ top: delta, behavior: 'instant' });
  return true;
}

export const LATER = 'tmt-block-later';

export interface LaterBlocks {
  /** The space above a linked block incorporates the first measured rows. */
  measured: boolean;
  /** The blocks whose turn has not come. */
  ids: ReadonlySet<string>;
  /** The room of a run of them, from the block before it to the one after it. */
  room(run: readonly string[], before: string | undefined): number;
}

/**
 * The blocks near the window are drawn first and the others right after, in small pieces (#9038).
 * The same component draws a block in either phase. Until its turn a run of blocks is room only.
 */
export function useLaterBlocks(
  root: RefObject<HTMLElement | null>,
  tree: BlockTree,
  pageId: string | undefined,
  /** Where the window goes on opening: to the block that the address names, or as deep as Back,
   * Forward or a reload had it. */
  opens: { block?: string; depth?: number },
): LaterBlocks {
  const latest = useRef(tree);
  latest.current = tree;
  const order = useCallback(() => latest.current.children(PAGE_PARENT).map(({ id }) => id), []);
  const known = useRef<BlockPlaces>(undefined);
  const share = useRef<(type: string) => number>(() => 1);
  const guess = useCallback((id: string) => {
    const block = latest.current.get(id);
    return block ? guessStep(latest.current, block, Math.min(720, innerWidth - 32)) : 0;
  }, []);
  const step = useCallback(
    (id: string) =>
      known.current?.sizes.get(id)?.[0] ??
      guess(id) * share.current(latest.current.get(id)?.type ?? ''),
    [guess],
  );
  /** The block of the page's own level that holds this one. */
  const topLevel = useCallback((id: string) => {
    let at = id;
    for (
      let up = latest.current.parentOf(at);
      up !== PAGE_PARENT;
      up = latest.current.parentOf(at)
    ) {
      if (up === undefined) return undefined;
      at = up;
    }
    return at;
  }, []);
  const [later, setLater] = useState<ReadonlySet<string>>(() => {
    if (!pageId) return new Set();
    const ids = order();
    const left = leftPages.back(pageId);
    const places = (known.current = left?.blocks);
    const start = opens.block && topLevel(opens.block);
    // A depth says nothing of the block that stands there until all of them stand.
    if (!places && opens.depth) return new Set();
    const anchor = start
      ? { id: start, top: 0 }
      : places && anchorNow(places, (id) => ids.includes(id));
    const near = nearBlocks(
      ids,
      step,
      anchor ? ids.indexOf(anchor.id) : 0,
      anchor?.top ?? 0,
      innerHeight,
    );
    // The caret goes back into its block, wherever the window stands, and the keys go on from there
    // into the block before or after it.
    const caret = left?.caret && topLevel(left.caret.cell?.table ?? left.caret.id);
    const at = caret === undefined ? -1 : ids.indexOf(caret);
    return new Set(ids.filter((id, n) => !near.has(id) && (at < 0 || Math.abs(n - at) > 1)));
  });
  const waits = useRef(later);
  waits.current = later;

  useLayoutEffect(() => {
    if (!pageId) return;
    const page: Shown = {
      body: () => bodyOf(root.current),
      order,
      step,
      complete: () => waits.current.size && flushSync(() => setLater(new Set())),
      drawNear: (id) => {
        const ids = order();
        const at = ids.indexOf(topLevel(id) ?? '');
        if (at < 0 || !waits.current.has(ids[at]!)) return;
        const near = nearBlocks(ids, step, at, innerHeight / 2, innerHeight);
        flushSync(() => setLater((all) => new Set([...all].filter((id) => !near.has(id)))));
      },
      known: known.current,
    };
    shown = page;
    return () => {
      if (shown === page) shown = undefined;
    };
  }, [root, order, pageId, step, topLevel]);

  // The first blocks tell how high the others will be, before anybody sees the page's height.
  const [measured, setMeasured] = useState(false);
  useLayoutEffect(() => {
    if (!pageId || !waits.current.size) return;
    share.current = measuredShare(
      [...(readPlaces()?.sizes ?? [])]
        .filter(([id]) => !known.current?.sizes.has(id) && !waits.current.has(id))
        .map(([id, [real]]) => ({
          type: latest.current.get(id)?.type ?? '',
          guessed: guess(id),
          real,
        })),
    );
    setMeasured(true);
  }, [guess, pageId]);

  // Blocks lower than their room would shrink the page: the room at its end keeps the difference,
  // so that on a first visit the scrollbar goes one way.
  const tallest = useRef(0);
  useLayoutEffect(() => {
    const page = bodyOf(root.current);
    if (!page || !measured || !later.size) return;
    const height = page.offsetHeight;
    const end = page.lastElementChild;
    if (height < tallest.current && end instanceof HTMLElement && end.classList.contains(LATER))
      end.style.height = `${end.offsetHeight + tallest.current - height}px`;
    else tallest.current = height;
  }, [later, measured, root]);

  const open = later.size > 0;
  useLayoutEffect(() => {
    if (!open) return;
    const near = () => {
      // What the window reaches now, and as much again on both sides, before the next frame.
      const reached = new Set<string>();
      for (const room of root.current?.querySelectorAll<HTMLElement>(`.${LATER}`) ?? []) {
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
    };
    const key = (event: KeyboardEvent) => {
      // Find, select all, the way to the browser's menu, and the keys that travel over the page.
      if (event.metaKey || event.ctrlKey || /^(Alt|F\d|End|Home|Page|Arrow|Tab)/.test(event.key))
        completePage();
    };
    // The browser's own menus lie outside the page: its Find and its Print see every block.
    const page = document.documentElement;
    // A finger leaves with every touch, on its way to nothing.
    const left = (event: PointerEvent) => event.pointerType === 'mouse' && completePage();
    page.addEventListener('pointerleave', left);
    addEventListener('beforeprint', completePage);
    addEventListener('blur', completePage);
    addEventListener('keydown', key, true);
    addEventListener('scroll', near, { passive: true });
    return () => {
      page.removeEventListener('pointerleave', left);
      removeEventListener('beforeprint', completePage);
      removeEventListener('blur', completePage);
      removeEventListener('keydown', key, true);
      removeEventListener('scroll', near);
    };
  }, [open, root]);

  // Blocks that came after the router placed the page go to their place before they are painted. In
  // the same commit the router still comes after this, and takes the place then.
  useLayoutEffect(() => {
    const left = pageId ? leftPages.back(pageId) : undefined;
    if (left?.blocks && left.depth) placeBack(left.blocks);
  }, [pageId]);
  useEffect(() => {
    if (pageId) leftPages.placed(pageId);
  }, [pageId]);

  // One piece, a frame, the next piece: below the window first, then above it.
  useEffect(() => {
    if (!later.size) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const frame = requestAnimationFrame(() => {
      timer = setTimeout(() => {
        const ids = order();
        const drawn = ids.findIndex((id) => !later.has(id));
        const below = ids.slice(Math.max(0, drawn)).filter((id) => later.has(id));
        const above = ids.slice(0, Math.max(0, drawn)).filter((id) => later.has(id));
        // Draw the short piece first. A full last piece spreads the error in the remaining
        // height estimate over more rows. Earlier corrections still have a spacer below them.
        const next = new Set(
          below.length ? below.slice(0, below.length % STEP || STEP) : above.slice(-STEP),
        );
        startTransition(() =>
          // Blocks that are gone from the page leave with the last piece.
          setLater((all) => new Set(next.size ? [...all].filter((id) => !next.has(id)) : [])),
        );
      });
    });
    return () => {
      cancelAnimationFrame(frame);
      clearTimeout(timer);
    };
  }, [later, order]);

  return {
    measured: measured || !later.size,
    ids: later,
    room: (run, before) => {
      const size = before === undefined ? undefined : known.current?.sizes.get(before);
      return run.reduce((sum, id) => sum + step(id), size ? size[0] - size[1] : 0);
    },
  };
}
