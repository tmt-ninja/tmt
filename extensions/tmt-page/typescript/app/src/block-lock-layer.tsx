import { completePage } from './later-blocks.js';
import './block-lock-layer.css';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type RefObject,
} from 'react';
import { flushSync } from 'react-dom';
import { BrowserAction } from '@tmt/browser-ui/react';
import { BlockToast } from '@tmt/browser-ui/blocks';
import { advance, type Changed, type Left, type Visit } from './block-lock-visits.js';
import {
  inRegion,
  lockedRegions,
  pictureBands,
  regionBox,
  type FrameBox,
} from './block-lock-frames.js';
import type { BlockLock } from './edit-lock-layer.js';
import type { OutlineAgent } from './page-outline.js';
import { clearRecentUpdate } from './recent-update.js';
import { text } from './strings.js';

interface Drawn {
  readonly key: string;
  readonly holder: BlockLock['holder'];
  readonly state: Visit['state'];
  /** It says what changed, until it is gone; one that changed nothing goes as it was. */
  readonly updated: boolean;
  /** The region's first block. */
  readonly first: string;
  readonly box: FrameBox;
  /** The frame's tint, without the blocks that show a picture. */
  readonly tint?: string;
}
export interface BlockLockLayerProps {
  readonly stage: RefObject<HTMLElement | null>;
  /** The live locks; the same array while none changed. */
  readonly locks: readonly BlockLock[];
  /** What someone else changed under a lock; the page adds it, and its release takes it. */
  readonly changed: Changed;
  /** The outline's headings, and where it learns in which of their sections an agent is. */
  readonly headings: readonly { readonly id: string }[];
  readonly onSections: (agents: ReadonlyMap<string, OutlineAgent>) => void;
}
interface Question {
  readonly block: HTMLElement;
  readonly holder: BlockLock['holder'];
  readonly left: number;
  readonly top: number;
}

const strings = text.blockLock;
const INKS = ['working', 'review', 'link', 'waiting'].map((name) => `var(--tmt-ui-color-${name})`);
/** How far a frame reaches past its blocks. Above and below little: list items stand close together. */
const INSET = 6;
const INSET_BLOCK = 1;
/** The name rises this far over the frame's edge. */
const NAME_RISE = 21;
/** Between the column and a name beside it; the most room it takes and the least it needs. */
const NAME_GAP = 14;
/** A name's height and the space to the next one. */
const NAME_LINE = 28;
const NAME_ROOM = 320;
const NAME_LEAST = 120;
const QUESTION_WIDTH = 330;
const DONE_MS = 8000;

/** The first agent seen on the page takes the working tone, the next ones the others; an agent keeps
 * its tone while the page is open. */
function useTones(): (holder: string) => number {
  const seen = useRef(new Map<string, number>());
  return useCallback((holder) => {
    if (!seen.current.has(holder)) seen.current.set(holder, seen.current.size % INKS.length);
    return seen.current.get(holder)!;
  }, []);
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

/** The block or one inside it changed. */
const touches = (block: HTMLElement, touched: ReadonlySet<string>) =>
  touched.has(block.dataset.blockId!) ||
  [...block.querySelectorAll<HTMLElement>('[data-block-id]')].some((inner) =>
    touched.has(inner.dataset.blockId!),
  );

/** The regions, measured again when a block or the column moves or changes size. */
function useRegions(
  stage: RefObject<HTMLElement | null>,
  visits: readonly Visit[],
  changed: Changed,
): Drawn[] {
  const [drawn, setDrawn] = useState<Drawn[]>([]);
  useLayoutEffect(() => {
    const page = stage.current;
    // Nothing to draw: nothing on the page is watched.
    if (!page || !visits.length) return setDrawn((old) => (old.length ? [] : old));
    const measure = () => {
      const origin = page.getBoundingClientRect();
      const place = (block: HTMLElement) => {
        const { left, top, width, height } = block.getBoundingClientRect();
        return { left: left - origin.left, top: top - origin.top, width, height };
      };
      const next = visits.flatMap(({ key, holder, state, shown, touched }) => {
        const blocks = new Set(shown);
        // What the agent puts into its region belongs to it at once.
        for (const [block, locked] of changed) if (shown.has(locked)) blocks.add(block);
        return lockedRegions(page, blocks).flatMap((region, at): Drawn[] => {
          const box = regionBox(region, place);
          if (!box) return [];
          if (touched.size && !region.some((block) => touches(block, touched))) return [];
          // The region speaks for everything in it, also for what is between the agent's blocks.
          for (const own of page.querySelectorAll<HTMLElement>('[data-recent-update]'))
            if (inRegion(region, own)) clearRecentUpdate(own);
          return [
            {
              key: `${key}:${at}`,
              holder,
              state,
              updated: touched.size > 0,
              first: region[0]!.dataset.blockId!,
              box,
              tint: tintPath(box, pictureBands(region, place)),
            },
          ];
        });
      });
      setDrawn((old) => (JSON.stringify(old) === JSON.stringify(next) ? old : next));
    };
    // In the frame that shows the page's change: a region never stands a frame behind its blocks.
    const follow = () => flushSync(measure);
    const sizes = new ResizeObserver(follow);
    const watch = () => {
      sizes.disconnect();
      sizes.observe(page);
      for (const block of page.querySelectorAll('[data-block-id]')) sizes.observe(block);
    };
    // The layer is outside the blocks it measures, so drawing never answers itself.
    const changes = new MutationObserver((records) => {
      if (records.every((row) => (row.target as Element).closest?.('.block-lock-layer'))) return;
      watch();
      follow();
    });
    changes.observe(page, {
      childList: true,
      subtree: true,
      attributeFilter: ['open', 'hidden', 'data-recent-update'],
    });
    document.fonts?.addEventListener('loadingdone', measure);
    watch();
    measure();
    return () => {
      sizes.disconnect();
      changes.disconnect();
      document.fonts?.removeEventListener('loadingdone', measure);
    };
  }, [stage, visits, changed]);
  return drawn;
}

/** The room for a name beside the column, from `from` to the end of the page's own area: the rail and
 * the side panels are outside it. `undefined` when it is too narrow. */
function roomBeside(area: Element, from: number): number | undefined {
  const room = Math.min(NAME_ROOM, Math.floor(area.getBoundingClientRect().right - from) - 8);
  return room >= NAME_LEAST ? room : undefined;
}

interface Names {
  /** The regions that say their agent's name: for each agent the first one in sight. */
  named: ReadonlySet<string>;
  /** Of those, the ones whose top has scrolled away, with the room beside them. */
  passed: ReadonlyMap<string, number | undefined>;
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
  const [names, setNames] = useState<Names>({ named: new Set(), passed: new Map() });
  useLayoutEffect(() => {
    const area = stage.current?.closest('.structured-layout') ?? stage.current;
    const look = () => {
      const rows = [...(layer.current?.querySelectorAll<HTMLElement>('.block-lock-frame') ?? [])]
        .map((node, at) => ({ node, ...drawn[at]!, rect: node.getBoundingClientRect() }))
        .sort((a, b) => a.rect.top - b.rect.top);
      const passed = new Map<string, number | undefined>();
      const named = new Map<string, string>();
      for (const { node, key, holder, rect } of rows) {
        // The line at which the names stop scrolling, as the stylesheet sets it.
        const line = parseFloat(getComputedStyle(node.querySelector('.block-lock-chip')!).top) || 0;
        const name = rect.top - NAME_RISE;
        if (
          named.has(holder.id) ||
          rect.bottom < line + NAME_LINE ||
          name + NAME_LINE > innerHeight
        )
          continue;
        named.set(holder.id, key);
        if (name < line) passed.set(key, roomBeside(area!, rect.right + NAME_GAP));
      }
      const room = area
        ? roomBeside(area, layer.current!.getBoundingClientRect().right)
        : undefined;
      const next: Names = { named: new Set(named.values()), passed, room };
      const same = (names: Names) =>
        JSON.stringify([[...names.named], [...names.passed], names.room ?? 0]);
      setNames((old) => (same(old) === same(next) ? old : next));
    };
    look();
    if (!drawn.length || !area) return;
    addEventListener('scroll', look, { capture: true, passive: true });
    addEventListener('resize', look);
    const size = new ResizeObserver(look);
    size.observe(area);
    return () => {
      removeEventListener('scroll', look, { capture: true });
      removeEventListener('resize', look);
      size.disconnect();
    };
  }, [layer, stage, drawn]);
  return names;
}

/** The agents on the page, from the live locks and what changed under them. */
function useVisits(
  locks: readonly BlockLock[],
  changed: Changed,
  onLeft: (left: Left) => void,
): readonly Visit[] {
  const [visits, setVisits] = useState<ReadonlyMap<string, Visit>>(new Map());
  const held = useRef(visits);
  const latest = useRef(onLeft);
  latest.current = onLeft;
  useLayoutEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const step = () => {
      const now = Date.now();
      const { visits: next, left, next: again } = advance(held.current, locks, changed, now);
      held.current = next;
      setVisits(next);
      for (const row of left) latest.current(row);
      if (again !== undefined) timer = setTimeout(step, Math.max(0, again - now));
    };
    step();
    return () => clearTimeout(timer);
  }, [locks, changed]);
  return useMemo(() => [...visits.values()], [visits]);
}

/** Tells the outline in which sections agents are at work, and which they changed just now. A block is
 * in the section of the last heading before it. */
function useSections(
  { stage, headings, onSections, changed }: BlockLockLayerProps,
  visits: readonly Visit[],
  drawn: readonly Drawn[],
  tone: (holder: string) => number,
) {
  const told = useRef('[]');
  useLayoutEffect(() => {
    const ids = new Set(headings.map(({ id }) => id));
    const agents = new Map<string, OutlineAgent>();
    for (const { holder, state, shown, touched } of visits) {
      if (state === 'hidden') continue;
      const own = new Set(state === 'working' ? shown : touched);
      if (state === 'working')
        for (const [block, locked] of changed) if (shown.has(locked)) own.add(block);
      let section: string | undefined;
      for (const block of stage.current?.querySelectorAll<HTMLElement>('[data-block-id]') ?? []) {
        const id = block.dataset.blockId!;
        if (ids.has(id)) section = id;
        const held = section === undefined ? undefined : agents.get(section);
        // Who is still at work comes before what was changed just now.
        if (!section || held?.names.includes(holder.name)) continue;
        if (held?.state === 'working' && state !== 'working') continue;
        let at: HTMLElement | null | undefined = block;
        while (at && !own.has(at.dataset.blockId!))
          at = at.parentElement?.closest<HTMLElement>('[data-block-id]');
        if (!at) continue;
        const beside = held?.state === state ? held : undefined;
        agents.set(section, {
          names: [...(beside?.names ?? []), holder.name],
          inks: [...(beside?.inks ?? []), INKS[tone(holder.id)]!],
          state,
        });
      }
    }
    const next = JSON.stringify([...agents]);
    if (next === told.current) return;
    told.current = next;
    onSections(agents);
  }, [stage, headings, onSections, changed, visits, drawn, tone]);
  useEffect(() => () => onSections(new Map()), [onSections]);
}

/** Shows which blocks agents are changing (#8722). Everything here is over the page and takes no
 * room in it. A person is never held back: a click in a locked block edits as always, and asks once
 * per visit whether to wait. */
export function BlockLockLayer(props: BlockLockLayerProps) {
  const { stage, locks, changed } = props;
  const asked = useRef(new Set<string>());
  const waiting = useRef(new Set<string>());
  const [question, setQuestion] = useState<Question>();
  const [done, setDone] = useState<Left>();
  const visits = useVisits(locks, changed, (left) => {
    asked.current.delete(left.holder.id);
    if (waiting.current.delete(left.holder.id)) setDone(left);
  });
  const holding = useMemo(() => visits.filter((visit) => visit.locked.size), [visits]);
  const drawn = useRegions(stage, visits, changed);
  const tone = useTones();
  useSections(props, visits, drawn, tone);
  const open =
    question &&
    visits.some(
      ({ holder, quiet, locked }) => holder.id === question.holder.id && (quiet || locked.size),
    )
      ? question
      : undefined;

  useEffect(() => {
    const page = stage.current;
    if (!page || !holding.length) return;
    const ask = (event: MouseEvent) => {
      const target = event.target as Element;
      if (target.closest('.block-lock-layer')) return;
      const clicked = target.closest<HTMLElement>('[data-block-id]');
      let block = clicked;
      let holder: BlockLock['holder'] | undefined;
      while (block && !holder) {
        const id = block.dataset.blockId!;
        holder = holding.find((visit) => visit.locked.has(id))?.holder;
        block = block.parentElement?.closest<HTMLElement>('[data-block-id]') ?? null;
      }
      if (!clicked || !holder) return setQuestion(undefined);
      if (asked.current.has(holder.id)) return;
      asked.current.add(holder.id);
      const origin = page.getBoundingClientRect();
      setQuestion({
        block: clicked,
        holder,
        left: Math.max(0, Math.min(event.clientX - origin.left, origin.width - QUESTION_WIDTH)),
        top: event.clientY - origin.top + 20,
      });
    };
    page.addEventListener('click', ask);
    return () => page.removeEventListener('click', ask);
  }, [stage, holding]);
  // The click opens the editor after the question was asked. Keep its last selection as
  // focus leaves for the buttons, including when someone tabs through Wait first.
  const resume = useRef<(() => void) | undefined>(undefined);
  useLayoutEffect(() => {
    if (!open) return;
    const { block } = open;
    const remember = ({ target }: FocusEvent) => {
      if (!(target instanceof HTMLElement) || !target.isContentEditable) return;
      const selection = document.getSelection();
      const range = selection?.rangeCount ? selection.getRangeAt(0).cloneRange() : undefined;
      resume.current = () => {
        if (!block.contains(target) || !target.isContentEditable) return;
        target.focus({ preventScroll: true });
        if (selection && range && target.contains(range.commonAncestorContainer)) {
          selection.removeAllRanges();
          selection.addRange(range);
        }
      };
    };
    block.addEventListener('blur', remember, true);
    return () => {
      block.removeEventListener('blur', remember, true);
      resume.current = undefined;
    };
  }, [open]);
  useEffect(() => {
    if (!done) return;
    const timer = setTimeout(() => setDone(undefined), DONE_MS);
    return () => clearTimeout(timer);
  }, [done]);

  const layer = useRef<HTMLDivElement>(null);
  const { named, passed, room } = useNames(layer, stage, drawn);
  // The label speaks for the agents at work of whom no region in sight says the name.
  const seen = new Set(drawn.filter(({ key }) => named.has(key)).map(({ holder }) => holder.id));
  const away = visits.filter(({ state, holder }) => state === 'working' && !seen.has(holder.id));
  const first = away[0];
  const visited = useRef(0);
  const go = (blocks: readonly string[]) => {
    const behavior = matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth';
    // A smooth way there passes over blocks that have to stand by then.
    completePage();
    for (const block of stage.current?.querySelectorAll<HTMLElement>('[data-block-id]') ?? [])
      if (blocks.includes(block.dataset.blockId!))
        return block.scrollIntoView({ block: 'center', behavior });
  };
  return (
    <div ref={layer} className="block-lock-layer">
      {first && (
        <div
          className="block-lock-lane"
          data-beside={room !== undefined || undefined}
          data-under={[...passed.values()].some((beside) => beside !== undefined) || undefined}
          style={
            {
              '--block-lock-room': `${room ?? 0}px`,
              '--block-lock-ink': INKS[tone(first.holder.id)],
            } as CSSProperties
          }
        >
          <button
            type="button"
            className="block-lock-who"
            data-tone={tone(first.holder.id)}
            onClick={() => {
              // Each click goes on to the next place.
              const places = drawn.filter(({ holder }) =>
                away.some((row) => row.holder.id === holder.id),
              );
              const place = places[visited.current++ % places.length];
              if (place) go([place.first]);
            }}
          >
            <span className="block-lock-dot" aria-hidden />
            {/* New words are new nodes: none counts as moved. */}
            <span key={first.holder.id} className="block-lock-name">
              {first.holder.name}
            </span>{' '}
            <span key={`${first.holder.id} says`}>
              {strings.changing(
                away.length - 1,
                away.reduce((sum, { locked }) => sum + locked.size, 0),
              )}
            </span>
          </button>
        </div>
      )}
      {drawn.map(({ key, holder, state, updated, box, tint }) => (
        <div
          key={key}
          className="block-lock-frame"
          data-testid="block-lock"
          data-tone={tone(holder.id)}
          data-updated={updated || undefined}
          data-leaving={state === 'leaving' || undefined}
          data-named={named.has(key) || undefined}
          data-beside={passed.get(key) !== undefined || undefined}
          aria-hidden
          style={
            {
              left: box.left - INSET,
              top: box.top - INSET_BLOCK,
              '--block-lock-ink': INKS[tone(holder.id)],
              '--block-lock-width': `${box.width}px`,
              '--block-lock-room': `${passed.get(key) ?? 0}px`,
              height: box.height + 2 * INSET_BLOCK,
            } as CSSProperties
          }
        >
          <span className="block-lock-tint" style={{ clipPath: tint }} />
          {/* Its end stays where it is; a new one, so its other words never count as a move. */}
          <span key={updated ? 'updated' : 'at-work'} className="block-lock-chip">
            {updated ? (
              <span className="block-lock-name">
                {text.updatedJustNow} · {holder.name}
              </span>
            ) : (
              <>
                <span className="block-lock-dot" />
                <span className="block-lock-name">{holder.name}</span>{' '}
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
              onActivate={() => {
                resume.current?.();
                setQuestion(undefined);
              }}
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
