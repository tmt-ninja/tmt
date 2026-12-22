import './block-lock-layer.css';
import {
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type RefObject,
} from 'react';
import { BrowserAction } from '@tmt/browser-ui/react';
import { BlockToast } from '@tmt/browser-ui/blocks';
import { advance, type Left, type Visit } from './block-lock-visits.js';
import { lockedRuns, lockFrames, pictureBands, type FrameBox } from './block-lock-frames.js';
import type { BlockLock } from './edit-lock-layer.js';
import { text } from './strings.js';

/** What one frame says: an agent at work on these blocks, or that it just changed them. */
interface Mark {
  readonly key: string;
  readonly holder: BlockLock['holder'];
  readonly blocks: readonly string[];
  readonly updated: boolean;
}
interface Drawn {
  readonly key: string;
  readonly mark: Mark;
  /** The frame's first block. */
  readonly first: string;
  readonly box: FrameBox;
  /** The frame's tint, without the blocks that show a picture. */
  readonly tint?: string;
}
export interface BlockLockLayerProps {
  readonly stage: RefObject<HTMLElement | null>;
  /** The live locks; the same array while none changed. */
  readonly locks: readonly BlockLock[];
  /** Locked blocks that someone else changed; the page adds them, and a visit's end takes them. */
  readonly changed: Set<string>;
}
interface Question {
  readonly holder: BlockLock['holder'];
  readonly left: number;
  readonly top: number;
}

const strings = text.blockLock;
const TONES = 4;
/** How far a frame reaches past its blocks. Above and below little: list items stand close together. */
const INSET = 6;
const INSET_BLOCK = 1;
/** The name rises this far over the frame's edge. */
const NAME_RISE = 17;
/** Between the column and a name beside it; the most room it takes and the least it needs. */
const NAME_GAP = 14;
/** A name's height and the space to the next one. */
const NAME_LINE = 28;
const NAME_ROOM = 320;
const NAME_LEAST = 120;
const QUESTION_WIDTH = 330;
const DONE_MS = 8000;
const UPDATED_MS = 3000;

/** The first agent seen on the page takes the working tone, the next ones the others; an agent keeps
 * its tone while the page is open. */
function useTones(): (holder: string) => number {
  const seen = useRef(new Map<string, number>());
  return (holder) => {
    if (!seen.current.has(holder)) seen.current.set(holder, seen.current.size % TONES);
    return seen.current.get(holder)!;
  };
}

/** The frame's area without `bands`, for `clip-path`. */
function tintPath(
  box: FrameBox,
  bands: readonly { top: number; bottom: number }[],
): string | undefined {
  if (!bands.length) return;
  // Each band goes to the frame's side lines, or there would be a thin stripe beside the picture.
  const whole = `M0 0H9999V${box.height + 2 * INSET_BLOCK}H0Z`;
  const cut = bands.map(
    ({ top, bottom }) => `M0 ${top - box.top}h9999v${bottom - top + INSET_BLOCK}H0Z`,
  );
  return `path(evenodd, "${whole}${cut.join('')}")`;
}

/** The frames, measured again when a block or the column moves or changes size. */
function useFrames(stage: RefObject<HTMLElement | null>, marks: readonly Mark[]): Drawn[] {
  const [drawn, setDrawn] = useState<Drawn[]>([]);
  useLayoutEffect(() => {
    const page = stage.current;
    // Nothing to draw: nothing on the page is watched.
    if (!page || !marks.length) return setDrawn((old) => (old.length ? [] : old));
    const measure = () => {
      const origin = page.getBoundingClientRect();
      const place = (block: HTMLElement) => {
        const { left, top, width, height } = block.getBoundingClientRect();
        return { left: left - origin.left, top: top - origin.top, width, height };
      };
      const next = marks.flatMap((mark) =>
        lockFrames(lockedRuns(page, new Set(mark.blocks)), place).map(({ blocks, box }) => ({
          key: `${mark.key}:${blocks[0]!.dataset.blockId}`,
          mark,
          first: blocks[0]!.dataset.blockId!,
          box,
          tint: tintPath(box, pictureBands(blocks, place)),
        })),
      );
      setDrawn((old) => (JSON.stringify(old) === JSON.stringify(next) ? old : next));
    };
    const sizes = new ResizeObserver(measure);
    const watch = () => {
      sizes.disconnect();
      sizes.observe(page);
      for (const block of page.querySelectorAll('[data-block-id]')) sizes.observe(block);
    };
    // The layer is outside the blocks it measures, so drawing never answers itself.
    const changes = new MutationObserver((records) => {
      if (records.every((row) => (row.target as Element).closest?.('.block-lock-layer'))) return;
      watch();
      measure();
    });
    changes.observe(page, { childList: true, subtree: true, attributeFilter: ['open', 'hidden'] });
    document.fonts?.addEventListener('loadingdone', measure);
    watch();
    measure();
    return () => {
      sizes.disconnect();
      changes.disconnect();
      document.fonts?.removeEventListener('loadingdone', measure);
    };
  }, [stage, marks]);
  return drawn;
}

/** The room for a name beside the column, from `from` to the end of the page's own area: the rail and
 * the side panels are outside it. `undefined` when it is too narrow. */
function roomBeside(area: Element, from: number): number | undefined {
  const room = Math.min(NAME_ROOM, Math.floor(area.getBoundingClientRect().right - from) - 8);
  return room >= NAME_LEAST ? room : undefined;
}

interface Names {
  /** Frames whose top has scrolled away while the rest is in sight, with the room beside them. */
  passed: ReadonlyMap<string, number | undefined>;
  /** A working frame is at the label's place, so its own name is enough. */
  near: boolean;
  /** The room beside the column for the label. */
  room?: number;
}

/** Where the names stand while the page scrolls. All stop at one line under the page's bar, so none
 * meets the title or the document tabs in it. */
function useNames(
  layer: RefObject<HTMLElement | null>,
  stage: RefObject<HTMLElement | null>,
  drawn: readonly Drawn[],
): Names {
  const [names, setNames] = useState<Names>({ passed: new Map(), near: false });
  useLayoutEffect(() => {
    const rows = [...(layer.current?.querySelectorAll<HTMLElement>('.block-lock-frame') ?? [])];
    const area = stage.current?.closest('.structured-layout') ?? stage.current;
    if (!rows.length || !area)
      return setNames((old) =>
        old.passed.size || old.near ? { passed: new Map(), near: false } : old,
      );
    // The line at which the names stop scrolling, as the stylesheet sets it.
    const line = parseFloat(getComputedStyle(rows[0]!.querySelector('.block-lock-chip')!).top) || 0;
    const look = () => {
      const room = roomBeside(area, layer.current!.getBoundingClientRect().right);
      // Beside the column only a name that is there too can meet the label.
      const reach = line + (room === undefined ? NAME_LINE : 0);
      const passed = new Map<string, number | undefined>();
      let near = false;
      for (const [at, row] of rows.entries()) {
        const { top, bottom, right } = row.getBoundingClientRect();
        // The 1px line at the frame's top has left, as the observers below see it.
        const name = top + 1 - NAME_RISE;
        if (bottom < line) continue;
        if (name < reach && !drawn[at]!.mark.updated) near = true;
        if (name < line) passed.set(drawn[at]!.key, roomBeside(area, right + NAME_GAP));
      }
      const next: Names = { passed, near, room };
      setNames((old) =>
        old.near === near &&
        old.room === room &&
        old.passed.size === passed.size &&
        [...passed].every(([key, beside]) => old.passed.has(key) && old.passed.get(key) === beside)
          ? old
          : next,
      );
    };
    look();
    // Below the window counts as in sight, so a jump past a frame's top is seen too.
    // One observer for each edge that `look` compares with.
    const watches = [line, line + NAME_RISE, line + NAME_LINE + NAME_RISE].map(
      (at) =>
        new IntersectionObserver(look, {
          rootMargin: `${-Math.round(at)}px 0px 1000000px 0px`,
        }),
    );
    for (const row of rows)
      for (const watch of watches) {
        watch.observe(row.querySelector('.block-lock-top')!);
        watch.observe(row);
      }
    const size = new ResizeObserver(look);
    size.observe(area);
    return () => {
      for (const watch of watches) watch.disconnect();
      size.disconnect();
    };
  }, [layer, stage, drawn]);
  return names;
}

/** The agents at work and what they just finished, from the live locks. */
function useVisits(
  locks: readonly BlockLock[],
  changed: Set<string>,
  onLeft: (left: Left) => void,
) {
  const [visits, setVisits] = useState<ReadonlyMap<string, Visit>>(new Map());
  const [updated, setUpdated] = useState<readonly (Mark & { until: number })[]>([]);
  const held = useRef(visits);
  const latest = useRef(onLeft);
  latest.current = onLeft;
  useLayoutEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const step = () => {
      const now = Date.now();
      const { visits: next, left, next: again } = advance(held.current, locks, now);
      held.current = next;
      setVisits(next);
      for (const row of left) latest.current(row);
      const fresh = left.flatMap(({ holder, blocks }) => {
        const ours = blocks.filter((block) => changed.delete(block));
        return ours.length
          ? [
              {
                key: `${holder.id}:${now}`,
                holder,
                blocks: ours,
                updated: true,
                until: now + UPDATED_MS,
              },
            ]
          : [];
      });
      if (fresh.length) setUpdated((old) => [...old, ...fresh]);
      if (again !== undefined) timer = setTimeout(step, Math.max(0, again - now));
    };
    step();
    return () => clearTimeout(timer);
  }, [locks, changed]);
  useEffect(() => {
    if (!updated.length) return;
    const timer = setTimeout(
      () => setUpdated((old) => old.filter((row) => row.until > Date.now())),
      Math.max(0, Math.min(...updated.map((row) => row.until)) - Date.now()) + 1,
    );
    return () => clearTimeout(timer);
  }, [updated]);
  const working = useMemo(
    () =>
      [...visits.values()].map(({ holder, blocks }): Mark => ({
        key: holder.id,
        holder,
        blocks: [...blocks.keys()],
        updated: false,
      })),
    [visits],
  );
  return { working, marks: useMemo(() => [...updated, ...working], [updated, working]) };
}

/** Shows which blocks agents are changing (#8722). Everything here is over the page and takes no
 * room in it. A person is never held back: a click in a locked block edits as always, and asks once
 * per visit whether to wait. */
export function BlockLockLayer({ stage, locks, changed }: BlockLockLayerProps) {
  const asked = useRef(new Set<string>());
  const waiting = useRef(new Set<string>());
  const [question, setQuestion] = useState<Question>();
  const [done, setDone] = useState<Left>();
  const { working, marks } = useVisits(locks, changed, (left) => {
    asked.current.delete(left.holder.id);
    if (waiting.current.delete(left.holder.id)) setDone(left);
  });
  const drawn = useFrames(stage, marks);
  const tone = useTones();
  const open =
    question && working.some((mark) => mark.holder.id === question.holder.id)
      ? question
      : undefined;

  useEffect(() => {
    const page = stage.current;
    if (!page || !working.length) return;
    const ask = (event: MouseEvent) => {
      const target = event.target as Element;
      if (target.closest('.block-lock-layer')) return;
      let block = target.closest<HTMLElement>('[data-block-id]');
      let holder: BlockLock['holder'] | undefined;
      while (block && !holder) {
        const id = block.dataset.blockId!;
        holder = working.find((mark) => mark.blocks.includes(id))?.holder;
        block = block.parentElement?.closest<HTMLElement>('[data-block-id]') ?? null;
      }
      if (!holder) return setQuestion(undefined);
      if (asked.current.has(holder.id)) return;
      asked.current.add(holder.id);
      const origin = page.getBoundingClientRect();
      setQuestion({
        holder,
        left: Math.max(0, Math.min(event.clientX - origin.left, origin.width - QUESTION_WIDTH)),
        top: event.clientY - origin.top + 20,
      });
    };
    page.addEventListener('click', ask);
    return () => page.removeEventListener('click', ask);
  }, [stage, working]);
  useEffect(() => {
    if (!done) return;
    const timer = setTimeout(() => setDone(undefined), DONE_MS);
    return () => clearTimeout(timer);
  }, [done]);

  const first = working[0];
  const layer = useRef<HTMLDivElement>(null);
  const [frameSeen, setFrameSeen] = useState(true);
  useEffect(() => {
    const seen = new Set<Element>();
    const watch = new IntersectionObserver((entries) => {
      for (const { target, isIntersecting } of entries)
        if (isIntersecting) seen.add(target);
        else seen.delete(target);
      setFrameSeen(seen.size > 0);
    });
    for (const frame of layer.current?.querySelectorAll('.block-lock-frame:not([data-updated])') ??
      [])
      watch.observe(frame);
    return () => watch.disconnect();
  }, [drawn]);
  const { passed, near, room } = useNames(layer, stage, drawn);
  const visited = useRef(0);
  const go = (blocks: readonly string[]) => {
    const behavior = matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth';
    for (const block of stage.current?.querySelectorAll<HTMLElement>('[data-block-id]') ?? [])
      if (blocks.includes(block.dataset.blockId!))
        return block.scrollIntoView({ block: 'center', behavior });
  };
  return (
    <div ref={layer} className="block-lock-layer">
      {first && (
        <div
          className="block-lock-lane"
          data-frame-seen={frameSeen || undefined}
          data-near={near || undefined}
          data-beside={room !== undefined || undefined}
          style={{ '--block-lock-room': `${room ?? 0}px` } as CSSProperties}
        >
          <button
            type="button"
            className="block-lock-who"
            data-tone={tone(first.holder.id)}
            onClick={() => {
              // Each click goes on to the next place.
              const places = drawn.filter(({ mark }) => !mark.updated);
              const place = places[visited.current++ % places.length];
              if (place) go([place.first]);
            }}
          >
            <span className="block-lock-dot" aria-hidden />
            <span className="block-lock-name">{first.holder.name}</span>{' '}
            <span>
              {strings.changing(
                working.length - 1,
                working.reduce((sum, mark) => sum + mark.blocks.length, 0),
              )}
            </span>
          </button>
        </div>
      )}
      {drawn.map(({ key, mark, box, tint }) => (
        <div
          key={key}
          className="block-lock-frame"
          data-testid="block-lock"
          data-tone={tone(mark.holder.id)}
          data-updated={mark.updated || undefined}
          data-beside={passed.get(key) !== undefined || undefined}
          aria-hidden
          style={
            {
              left: box.left - INSET,
              top: box.top - INSET_BLOCK,
              '--block-lock-width': `${box.width}px`,
              '--block-lock-room': `${passed.get(key) ?? 0}px`,
              height: box.height + 2 * INSET_BLOCK,
            } as CSSProperties
          }
        >
          <span className="block-lock-tint" style={{ clipPath: tint }} />
          <span className="block-lock-top" />
          <span className="block-lock-chip">
            {mark.updated ? (
              <span className="block-lock-name">
                {text.updatedJustNow} · {mark.holder.name}
              </span>
            ) : (
              <>
                <span className="block-lock-dot" />
                <span className="block-lock-name">{mark.holder.name}</span>{' '}
                <span className="block-lock-doing">{strings.here}</span>
              </>
            )}
          </span>
        </div>
      ))}
      {open && (
        <div
          className="block-lock-question"
          role="group"
          aria-label={strings.title(open.holder.name)}
          style={{ left: open.left, top: open.top }}
          onKeyDown={(event) => {
            if (event.key === 'Escape') setQuestion(undefined);
          }}
        >
          <strong>{strings.title(open.holder.name)}</strong>
          <p>{strings.body}</p>
          <div className="block-lock-actions">
            <BrowserAction
              type="button"
              variant="secondary"
              label={strings.wait}
              onActivate={() => {
                waiting.current.add(open.holder.id);
                setQuestion(undefined);
                (document.activeElement as HTMLElement | null)?.blur();
              }}
            />
            <BrowserAction
              type="button"
              variant="primary"
              label={strings.edit}
              onActivate={() => setQuestion(undefined)}
            />
          </div>
        </div>
      )}
      {done && (
        <div className="tmt-block-toast-place">
          <BlockToast
            undoLabel={strings.show}
            shortcut=""
            onUndo={() => {
              go(done.blocks);
              setDone(undefined);
            }}
          >
            {strings.done(done.holder.name)}
          </BlockToast>
        </div>
      )}
    </div>
  );
}
