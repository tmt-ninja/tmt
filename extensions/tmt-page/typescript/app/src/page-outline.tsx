import './page-outline.css';
import { createPortal } from 'react-dom';
import { ChevronDown, ChevronLeft, ChevronRight, List, Pin } from 'lucide-react';
import { BrowserIconAction, BrowserProgressBar } from '@tmt/browser-ui/react';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
} from 'react';
import { text } from './strings.js';
import { useMedia } from './use-media.js';
import type { SectionSummary } from './bootstrap.js';
import { sectionProgress, type OutlineSectionCount } from './section-view.js';
import { centeredScrollTop, scrollEdgeFade } from './frame-geometry.js';
import { topicMembers, type TopicItem } from './topics.js';
import { outlineExpanded } from './use-page-panels.js';

/** The agents at work in a section, or that changed it just now (#8818). */
export interface OutlineAgent {
  readonly names: readonly string[];
  /** Their colours on the page. */
  readonly inks: readonly string[];
  readonly state: 'working' | 'updated' | 'leaving';
}
function agentInk(agent?: OutlineAgent): CSSProperties | undefined {
  if (!agent) return;
  const inks = agent.state === 'working' ? agent.inks : ['var(--tmt-ui-color-mark-green)'];
  const share = 100 / inks.length;
  // Equal parts, each in one agent's colour.
  const parts = inks.map((ink, at) => `${ink} ${at * share}% ${(at + 1) * share}%`);
  return {
    '--page-outline-agent': inks[0],
    '--page-outline-agents': `linear-gradient(90deg, ${parts.join(', ')})`,
  } as CSSProperties;
}

/** A page's visible headings (structured blocks or HTML), kept in the trusted parent; the page view
 * and the shared reader (#6470) render it. */
export function PageOutline({
  headings,
  pending = false,
  locate,
  compact = false,
  sections,
  sectionCounts,
  collapsedRail = false,
  inlinePinFits = false,
  chatDock,
  waiting = 0,
  agents,
}: {
  /** `topic` marks a topic H2 (#7243): the strip groups it with its sub-headings, and its row
   * sits on the topic tint with the Topic chip. */
  headings: readonly {
    id: string;
    title: string;
    level: number;
    topic?: boolean;
    within?: string;
  }[];
  /** The loaded page has headings, but their blocks are not drawn yet. */
  pending?: boolean;
  /** `watch` reports each change of the page's layout until its return is called. With it, a jump
   * holds its heading where it landed until the person scrolls (#7419). */
  locate(id: string):
    | {
        top(): number;
        scrollTo(keyboard: boolean): void;
        watch?(changed: () => void): () => void;
      }
    | undefined;
  compact?: boolean;
  /** The page's counted sections by heading ID (#6619): a mark and count beside each. A heading
   * without one is an explanatory heading and gets no mark. */
  sections?: readonly SectionSummary[];
  /** Display-only per-heading to-do counts (#7108): lets headings past the 64-section contract
   * cap still draw a plain bar and `done/total` without computed-state colour. */
  sectionCounts?: readonly OutlineSectionCount[];
  /** The shell around the page has its side menu collapsed (#6833): on a wide screen the outline is
   * a strip of bars that floats the whole list while a pointer is over it. */
  collapsedRail?: boolean;
  /** Whether the container has room beside the content and marker lane for a pinned inline column
   * (#7108). When false, a pinned outline falls back to the strip without losing the pin preference. */
  inlinePinFits?: boolean;
  /** A mounted page keeps the outline and conversation in one side panel. */
  chatDock?: { element: HTMLElement | null; open: boolean; move(change: () => void): void };
  /** The page's question blocks still waiting for an answer (#6997): the panel says how many. */
  waiting?: number;
  /** The agents by heading ID. */
  agents?: ReadonlyMap<string, OutlineAgent>;
}) {
  const bySection = new Map((sections ?? []).map((section) => [section.id, section]));
  const byCount = new Map((sectionCounts ?? []).map((entry) => [entry.id, entry]));
  const hasSections = Boolean(sections?.length || sectionCounts?.length);
  const phone = useMedia('(max-width: 640px)');
  const wide = useMedia('(min-width: 901px)');
  const [floating, setFloating] = useState(false);
  // A pinned panel (#6997) stays open until it is unpinned: a pointer leaving, a click outside and a
  // jump to a section leave it. The choice is remembered for the next page.
  const [pinned, setPinned] = useState(outlineExpanded);
  const strip = collapsedRail && wide;
  // The phone bar has one mark for the whole page; an agent still at work comes first.
  const marks = [...(agents?.values() ?? [])];
  const first = marks.find(({ state }) => state === 'working') ?? marks[0];
  const pin = (next: boolean) => {
    const change = () => {
      setPinned(next);
      setFloating(false);
    };
    if (chatDock) chatDock.move(change);
    else change();
    requestAnimationFrame(() => {
      const target = next
        ? nav.current?.querySelector<HTMLButtonElement>('.page-outline-inline-head button')
        : (nav.current?.querySelector<HTMLButtonElement>('.outline-column-toggle button') ??
          stripButton.current);
      target?.focus({ preventScroll: true });
      // Restoring keyboard focus after unpinning must not reopen the popover.
      if (!next) setFloating(false);
    });
    try {
      if (next) localStorage.setItem('tmt:colab:outline-pin', 'pinned');
      else localStorage.removeItem('tmt:colab:outline-pin');
    } catch {
      /* The page stays usable without storage. */
    }
  };
  const stripButton = useRef<HTMLButtonElement>(null);
  const stripTicks = useRef<HTMLSpanElement>(null);
  // A framed jump can move the sticky panel away from the stationary pointer as it reaches the
  // bar. A real pointer move still dismisses it when it leaves the outline.
  const pickedAt = useRef<{ x: number; y: number } | null>(null);
  const column = strip && chatDock?.open ? chatDock.element : null;
  const [slot, setSlot] = useState<HTMLElement | null>(null);
  const dock = strip && pinned && chatDock ? (column ?? slot) : null;
  const leaveTimer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(leaveTimer.current), [column, pinned]);
  const inlinePinned = !!dock || (strip && pinned && !chatDock && inlinePinFits);
  const besideChat = strip && !inlinePinned;
  const anchor = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    // The workspace and its controls are siblings. Never pick up another page's drawer.
    const parent = anchor.current?.closest('.workspace')?.parentElement;
    setSlot(
      parent?.querySelector<HTMLElement>(':scope > .tmt-side-rail .page-outline-slot') ?? null,
    );
  }, [besideChat, headings.length, column]);
  useEffect(() => {
    if (!strip || inlinePinned) setFloating(false);
  }, [strip, inlinePinned, column]);
  const [preference, setPreference] = useState<boolean | undefined>(() => {
    try {
      const saved = localStorage.getItem('tmt:colab:outline');
      return saved === null ? undefined : saved === 'open';
    } catch {
      return undefined;
    }
  });
  // A transient list never restores over the document. The phone's structured
  // page keeps its reading position while the list is open, like compact HTML.
  const phoneMenu = phone && !compact && !!chatDock;
  const menu = (compact && !phone) || phoneMenu;
  const [menuOpen, setMenuOpen] = useState(false);
  const expanded = menu ? menuOpen : (preference ?? (!phone && !compact));
  const nav = useRef<HTMLElement>(null);
  const preview = useRef<HTMLDivElement>(null);
  const previewEnabled = !!chatDock;
  const [pointed, setPointed] = useState<number>();
  // The conversation clips its contents. Put the preview in the top layer so that
  // moving from the strip into the list never crosses a clipped part of the panel.
  useLayoutEffect(() => {
    const popup = preview.current;
    const edge = column ?? slot?.closest<HTMLElement>('.tmt-side-rail');
    if (!edge || !previewEnabled || !floating || inlinePinned || !popup) return;
    const place = () => {
      const box = edge.getBoundingClientRect();
      popup.style.top = `${box.top}px`;
      popup.style.right = `${innerWidth - box.left + 6}px`;
    };
    place();
    popup.showPopover();
    const observer = new ResizeObserver(place);
    observer.observe(edge);
    window.addEventListener('resize', place);
    return () => {
      observer.disconnect();
      window.removeEventListener('resize', place);
      if (popup.matches(':popover-open')) popup.hidePopover();
    };
  }, [column, slot, floating, inlinePinned, headings.length, previewEnabled]);
  const toggle = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!strip || !floating) {
      pickedAt.current = null;
      return;
    }
    const close = () => setFloating(false);
    const pointermove = (event: PointerEvent) => {
      const point = pickedAt.current;
      if (
        !point ||
        (Math.abs(event.clientX - point.x) < 1 && Math.abs(event.clientY - point.y) < 1)
      )
        return;
      pickedAt.current = null;
      if (!nav.current?.contains(event.target as Node)) close();
    };
    const pointerdown = (event: PointerEvent) => {
      if (!nav.current?.contains(event.target as Node)) close();
    };
    const keydown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      const focused = document.activeElement;
      const focusInOutline = nav.current?.contains(focused);
      if (!focusInOutline && focused !== document.body) return;
      event.stopPropagation();
      if (focusInOutline) stripButton.current?.focus();
      close();
    };
    document.addEventListener('pointerdown', pointerdown, true);
    document.addEventListener('pointermove', pointermove, true);
    document.addEventListener('keydown', keydown, true);
    window.addEventListener('blur', close);
    return () => {
      document.removeEventListener('pointerdown', pointerdown, true);
      document.removeEventListener('pointermove', pointermove, true);
      document.removeEventListener('keydown', keydown, true);
      window.removeEventListener('blur', close);
    };
  }, [strip, floating]);
  useEffect(() => {
    if (!menu || !menuOpen) return;
    const keydown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      setMenuOpen(false);
      toggle.current?.focus();
    };
    const pointerdown = (event: PointerEvent) => {
      if (!nav.current?.contains(event.target as Node)) setMenuOpen(false);
    };
    // A click in the page's own frame reaches only the frame; the parent sees its window lose focus.
    const blur = () => setMenuOpen(false);
    document.addEventListener('keydown', keydown);
    document.addEventListener('pointerdown', pointerdown, true);
    window.addEventListener('blur', blur);
    return () => {
      document.removeEventListener('keydown', keydown);
      document.removeEventListener('pointerdown', pointerdown, true);
      window.removeEventListener('blur', blur);
    };
  }, [menu, menuOpen]);
  const [current, setCurrent] = useState(0);
  const [visible, setVisible] = useState<ReadonlySet<string>>(() => new Set());
  const jump = useRef<{
    id: string;
    headingTop: number;
    settledAt?: number;
    timer?: number;
  } | null>(null);
  useEffect(() => () => window.clearTimeout(jump.current?.timer), []);
  // A jump is one scroll. A block above its heading can still change height afterwards (a mockup
  // that draws late, a question that takes its answer), and the block just above the heading is in
  // view, where the browser keeps that block still and lets the heading go. So the jump holds its
  // heading where it landed, against the page's own layout changes, until the person scrolls, types
  // or jumps again (#7419). `at` is the window's scroll position when the heading was last in place.
  const hold = useRef<{ id: string; top: number; at: number; unwatch(): void } | null>(null);
  const letGo = () => {
    hold.current?.unwatch();
    hold.current = null;
  };
  useEffect(() => letGo, []);
  /** Put the held heading back after a layout change. */
  const putBack = useCallback(() => {
    const held = hold.current;
    if (!held) return;
    const top = locate(held.id)?.top();
    const active = document.activeElement;
    // The heading left with its page, or the person is typing: the page is theirs.
    if (
      top === undefined ||
      (active instanceof HTMLElement &&
        (active.isContentEditable || active.matches('input, textarea, select')))
    )
      return letGo();
    if (Math.abs(top - held.top) >= 0.5)
      window.scrollBy({ top: top - held.top, behavior: 'instant' });
    // At the page's end the heading stays where the window can take it.
    held.top = locate(held.id)?.top() ?? top;
    held.at = scrollY;
    // The outline's mark follows the same landing.
    const selection = jump.current;
    if (selection?.id !== held.id) return;
    selection.headingTop = held.top;
    if (selection.settledAt !== undefined) selection.settledAt = scrollY;
  }, [locate]);
  // A click leaves the toggle focused without a frame, until the keyboard is used on it.
  const [pointer, setPointer] = useState(false);
  // Whether more of a long list or strip is above/below its visible part (#7108).
  const list = useRef<HTMLOListElement>(null);
  useEffect(() => {
    if (!floating) setPointed(undefined);
  }, [floating]);
  const [listFade, setListFade] = useState({ moreTop: false, moreBottom: false });
  const [stripFade, setStripFade] = useState({ moreTop: false, moreBottom: false });
  // Known before the first paint, so a long list opens with its fades and its current row in place.
  useLayoutEffect(
    () => (list.current ? watchFade(list.current, setListFade) : undefined),
    [expanded, floating, inlinePinned, headings, column, slot],
  );
  useLayoutEffect(
    () => (stripTicks.current ? watchFade(stripTicks.current, setStripFade) : undefined),
    [strip, inlinePinned, headings, slot, column],
  );
  // Keep the current tick centered inside a long scrollable strip (#7108).
  useLayoutEffect(() => {
    const container = stripTicks.current;
    if (!container) return;
    const active = container.querySelector<HTMLElement>('.page-outline-bar[data-current]');
    if (!active) return;
    container.scrollTop = centeredScrollTop({
      itemOffsetTop: active.offsetTop,
      itemHeight: active.offsetHeight,
      clientHeight: container.clientHeight,
      scrollHeight: container.scrollHeight,
    });
    setStripFade(fadeOf(container));
  }, [current, strip, inlinePinned, headings, slot, column]);
  // One owner for list scrolling. A preview follows the pointed tick even while
  // headings arrive, and stays still as the pointer crosses to the list.
  useLayoutEffect(() => {
    const container = list.current;
    if (!container || (!floating && !inlinePinned && !phoneMenu)) return;
    const tracking = floating && pointed !== undefined;
    if (floating && !tracking && preview.current?.matches(':hover')) return;
    const item = container.children[current];
    if (!item) return;
    const row = item.getBoundingClientRect();
    const box = container.getBoundingClientRect();
    let offset = (row.top + row.bottom - box.top - box.bottom) / 2;
    const target = tracking && container.children[pointed]?.getBoundingClientRect();
    if (target) {
      // Keep the reading position in view while possible. Only pan far enough
      // to bring a distant pointed row inside the list's edge fades.
      offset = Math.max(
        target.bottom - box.bottom + 32,
        Math.min(offset, target.top - box.top - 32),
      );
    }
    container.scrollTop += offset;
    setListFade(fadeOf(container));
  }, [current, pointed, floating, inlinePinned, headings, dock, phoneMenu, expanded]);
  useEffect(() => {
    if (!headings.length) return;
    const update = () => {
      const root = document.documentElement;
      const bar = document.querySelector<HTMLElement>('.tmt-ui-shell-bar, .tmt-ui-header');
      const viewportTop = bar?.getBoundingClientRect().bottom ?? 0;
      const tops = headings.map((heading) => locate(heading.id)?.top());
      // A short page can have a couple of pixels of shell overflow. Opening Chat
      // must not select the last section while the first is still fully visible.
      const end =
        scrollY > 2 &&
        scrollY + innerHeight >= root.scrollHeight - 2 &&
        (tops[0] === undefined || tops[0] < viewportTop);
      if (strip && !inlinePinned) {
        const next = new Set<string>();
        let sectionEnd = Infinity;
        for (let index = headings.length - 1; index >= 0; index--) {
          const top = tops[index];
          if (top === undefined) continue;
          if (top < innerHeight && sectionEnd > viewportTop) next.add(headings[index]!.id);
          sectionEnd = top;
        }
        setVisible((previous) =>
          previous.size === next.size && [...next].every((id) => previous.has(id))
            ? previous
            : next,
        );
      }
      const selection = jump.current;
      if (selection) {
        const index = headings.findIndex((heading) => heading.id === selection.id);
        const top = locate(selection.id)?.top();
        // The heading can also move inside a frame without changing the window's scroll position.
        // While the hold has it, a layout change that moved it is the hold's to undo, and it is
        // still the heading the person chose; the hold lets go first when the person scrolls.
        const held = hold.current?.id === selection.id;
        const moved =
          !held &&
          selection.settledAt !== undefined &&
          (Math.abs(scrollY - selection.settledAt) > 2 ||
            (top !== undefined && Math.abs(top - selection.headingTop) > 2));
        // Keep the clicked heading at the landing position even if rounding put it below the edge.
        // At the document bottom, the normal end rule picks the last heading in view.
        const landedAtEnd = end && selection.settledAt !== undefined;
        if (index >= 0 && !moved && !landedAtEnd) {
          if (top !== undefined && selection.settledAt === undefined) selection.headingTop = top;
          setCurrent(index);
          return;
        }
        // A shrinking block can clamp the window to the bottom before the resize observer
        // puts the heading back. Show the last visible section at the bottom, but keep
        // the chosen heading for the return scroll while its position is still held.
        if (index < 0 || !held) {
          window.clearTimeout(selection.timer);
          jump.current = null;
        }
      }
      const edge = viewportTop + (innerWidth <= 640 ? 64 : 24);
      let active = 0;
      tops.forEach((top, index) => {
        // The browser scrolls to whole pixels: a heading that a link, a mention or a return brought
        // here can stand a part of a pixel below its place (#9381).
        if (top !== undefined && top < edge + 1) active = index;
      });
      // A short last section never reaches the edge: once the page is scrolled to its end, the last
      // heading in view is current, so jumping to it marks it (#6833).
      if (end)
        tops.forEach((top, index) => {
          if (top !== undefined && top < innerHeight) active = Math.max(active, index);
        });
      setCurrent(active);
    };
    const settle = () => {
      const selection = jump.current;
      if (selection && selection.settledAt === undefined) {
        window.clearTimeout(selection.timer);
        selection.headingTop = locate(selection.id)?.top() ?? selection.headingTop;
        selection.settledAt = scrollY;
        update();
      }
    };
    const release = () => {
      letGo();
      if (jump.current === null) return;
      window.clearTimeout(jump.current.timer);
      jump.current = null;
      update();
    };
    const onScroll = () => {
      const held = hold.current;
      if (held) {
        const top = locate(held.id)?.top();
        if (top === undefined) letGo();
        // In place: the browser kept it there, or the hold did.
        else if (Math.abs(top - held.top) <= 2) held.at = scrollY;
        // A page that got shorter pulled the window back to its end, and the heading with it: the
        // layout's doing. The heading's place on the page changed, which no scroll does.
        else if (
          Math.abs(top - held.top + scrollY - held.at) > 2 &&
          scrollY < held.at &&
          scrollY + innerHeight >= document.documentElement.scrollHeight - 2
        )
          putBack();
        // Anything else is a scroll the person or the page made: the scrollbar, a link to another
        // place. A wheel, a touch and a key are caught as they start.
        else letGo();
      }
      const selection = jump.current;
      // A real scroll settles at scrollend, even when the animation outlasts the no-scroll timer.
      if (selection?.timer !== undefined) {
        window.clearTimeout(selection.timer);
        selection.timer = undefined;
      }
      update();
    };
    update();
    window.addEventListener('scroll', onScroll, { passive: true });
    window.addEventListener('resize', update);
    document.addEventListener('scrollend', settle);
    window.addEventListener('wheel', release, { passive: true });
    window.addEventListener('touchstart', release, { passive: true });
    window.addEventListener('keydown', release);
    return () => {
      window.removeEventListener('scroll', onScroll);
      window.removeEventListener('resize', update);
      document.removeEventListener('scrollend', settle);
      window.removeEventListener('wheel', release);
      window.removeEventListener('touchstart', release);
      window.removeEventListener('keydown', release);
    };
  }, [headings, locate, strip, inlinePinned, putBack]);
  // A page of blocks shows its outline from its first heading (#6951), so the outline's place beside
  // the column is never empty. A page with no heading has no sections, yet keeps that place: the
  // pinned panel's or the strip's lane, or the column open or closed as the reader last left it, so
  // its block column starts where it does on every other page. A page whose blocks are still being
  // read holds the same place, so its title never moves when they arrive (#7519). HTML pages and
  // the reader overlay their outline and show it from three headings, so only a page of blocks
  // reaches this.
  if (!headings.length)
    return (
      <div
        className="page-outline"
        data-placeholder=""
        data-opening={pending && strip && chatDock ? (pinned ? 'expanded' : 'strip') : undefined}
        data-inline-pinned={inlinePinned && !dock ? '' : undefined}
        data-strip={strip && (!inlinePinned || dock) ? '' : undefined}
        data-closed={!strip && !expanded ? '' : undefined}
        aria-hidden="true"
      />
    );
  function scrollToHeading(index: number, keyboard: boolean) {
    const { id } = headings[index]!;
    const target = locate(id);
    setCurrent(index);
    if (!target) return;
    window.clearTimeout(jump.current?.timer);
    jump.current = {
      id,
      headingTop: target.top(),
      // A jump to the current position may produce no scrollend.
      timer: window.setTimeout(() => {
        if (jump.current) jump.current.settledAt = scrollY;
      }, 500),
    };
    target.scrollTo(keyboard);
    letGo();
    if (!target.watch) return;
    const top = target.top();
    const held = { id, top, at: scrollY, unwatch: () => {} };
    hold.current = held;
    held.unwatch = target.watch(() => {
      if (hold.current === held) putBack();
    });
  }
  // One list of headings: in the column, the phone bar, the compact menu and the strip's float.
  function rows() {
    return (
      <ol
        className="page-outline-list"
        ref={list}
        data-more={listFade.moreBottom || undefined}
        data-more-top={listFade.moreTop || undefined}
        data-more-bottom={listFade.moreBottom || undefined}
      >
        {headings.map((heading, index) => (
          <li
            key={heading.id}
            data-level={heading.level}
            data-topic={heading.topic ? '' : undefined}
          >
            <button
              type="button"
              title={heading.title}
              aria-current={index === current ? 'location' : undefined}
              data-pointed={floating && pointed === index ? '' : undefined}
              onClick={(event) => {
                const keyboard = event.detail === 0;
                if (strip) {
                  if (!inlinePinned && !keyboard)
                    pickedAt.current = { x: event.clientX, y: event.clientY };
                  scrollToHeading(index, keyboard);
                } else if (menu) {
                  setMenuOpen(false);
                  toggle.current?.focus({ preventScroll: true });
                  // Finish closing the phone menu before starting the document scroll.
                  if (phoneMenu) requestAnimationFrame(() => scrollToHeading(index, keyboard));
                  else scrollToHeading(index, keyboard);
                } else if (innerWidth <= 640) {
                  setPreference(false);
                  try {
                    localStorage.setItem('tmt:colab:outline', 'closed');
                  } catch {
                    /* Optional preference. */
                  }
                  // Let the phone list close before starting the jump and tracking its scroll.
                  requestAnimationFrame(() => scrollToHeading(index, keyboard));
                } else scrollToHeading(index, keyboard);
              }}
            >
              <AgentDot agent={agents?.get(heading.id)} />
              <OutlineRow
                title={heading.title}
                topic={heading.topic}
                section={bySection.get(heading.id)}
                count={byCount.get(heading.id)}
              />
            </button>
          </li>
        ))}
      </ol>
    );
  }
  if (inlinePinned) {
    const outline = (
      <nav
        className="page-outline"
        data-inline-pinned=""
        data-pinned=""
        aria-label={text.pageOutline}
        ref={nav}
      >
        <div className="page-outline-inline-head">
          <span className="page-outline-float-title">
            {text.outline}
            {chatDock && (
              <span className="outline-position">
                {current + 1} / {headings.length}
              </span>
            )}
          </span>
          <BrowserIconAction
            type="button"
            variant="text"
            label={dock ? 'Collapse outline column' : text.outlineUnpin}
            pressed={dock ? undefined : true}
            icon={dock ? <ChevronRight aria-hidden="true" /> : <Pin aria-hidden="true" />}
            onActivate={(event) => {
              if (event.isTrusted) pin(false);
            }}
          />
        </div>
        <WaitingLine count={waiting} />
        {rows()}
      </nav>
    );
    if (!dock) return outline;
    return (
      <>
        <div ref={anchor} className="page-outline" data-placeholder="" data-strip="" aria-hidden />
        {createPortal(outline, dock)}
      </>
    );
  }
  if (strip) {
    const open = floating;
    const pinActive = pinned && (!chatDock || chatDock.open);
    const outline = (
      <nav
        className="page-outline"
        data-strip=""
        data-pinned={pinActive ? '' : undefined}
        aria-label={text.pageOutline}
        ref={nav}
        onPointerEnter={() => {
          window.clearTimeout(leaveTimer.current);
        }}
        onPointerLeave={(event) => {
          // Keyboard focus inside keeps the list open; a pointer's click does not, since the pin is
          // what keeps it (#6997).
          const point = pickedAt.current;
          if (
            point &&
            Math.abs(event.clientX - point.x) < 1 &&
            Math.abs(event.clientY - point.y) < 1
          )
            return;
          if (event.pointerType !== 'touch') {
            window.clearTimeout(leaveTimer.current);
            leaveTimer.current = window.setTimeout(() => {
              if (!nav.current?.querySelector(':focus-visible')) setFloating(false);
            }, 220);
          }
        }}
        onFocus={(event) => {
          if (event.target === stripButton.current && event.target.matches(':focus-visible'))
            setFloating(true);
        }}
        onBlur={(event) => {
          if (event.relatedTarget && !nav.current?.contains(event.relatedTarget as Node))
            setFloating(false);
        }}
      >
        {chatDock && (
          <div className="outline-column-toggle">
            <BrowserIconAction
              type="button"
              variant="text"
              label="Open outline column"
              icon={<ChevronLeft aria-hidden="true" />}
              onActivate={(event) => {
                if (event.isTrusted) pin(true);
              }}
            />
          </div>
        )}
        <button
          ref={stripButton}
          type="button"
          className="page-outline-strip"
          onPointerMove={(event) => {
            if (!chatDock || event.pointerType === 'touch') return;
            const tick = (event.target as Element).closest<HTMLElement>('[data-outline-index]');
            if (tick) setPointed(Number(tick.dataset.outlineIndex));
          }}
          onPointerEnter={(event) => {
            if (event.pointerType !== 'touch') setFloating(true);
          }}
          aria-expanded={open}
          aria-label={text.outline}
          onClick={(event) => {
            if (column) return pin(true);
            if (event.detail === 0) {
              setFloating(!floating);
              return;
            }
            setFloating(true);
            const tick = (event.target as Element).closest<HTMLElement>('[data-outline-index]');
            if (!tick) return;
            pickedAt.current = { x: event.clientX, y: event.clientY };
            scrollToHeading(Number(tick.dataset.outlineIndex), false);
          }}
        >
          <span
            ref={stripTicks}
            className="page-outline-strip-ticks"
            tabIndex={-1}
            data-more-top={stripFade.moreTop || undefined}
            data-more-bottom={stripFade.moreBottom || undefined}
          >
            {/* A topic and its sub-headings form one tinted group (#7243). */}
            {stripGroups(headings).map((group) => {
              const bars = group.items.map(({ heading, index }) => (
                <OutlineBar
                  key={heading.id}
                  index={index}
                  level={heading.level}
                  topic={heading.topic}
                  section={bySection.get(heading.id)}
                  count={byCount.get(heading.id)}
                  current={index === current}
                  visible={visible.has(heading.id)}
                  agent={agents?.get(heading.id)}
                />
              ));
              return group.topic ? (
                <span key={group.topic} className="page-outline-topic">
                  {bars}
                </span>
              ) : (
                bars
              );
            })}
          </span>
        </button>
        {(open || slot || column) && (
          <div
            ref={preview}
            popover={chatDock && (column || slot) ? 'manual' : undefined}
            onPointerEnter={() => setPointed(undefined)}
            className="page-outline-float"
            inert={!open}
            aria-hidden={!open}
          >
            <div className="page-outline-float-head">
              <span className="page-outline-float-title">
                {text.outline}
                {chatDock && (
                  <span className="outline-position">
                    {current + 1} / {headings.length}
                  </span>
                )}
              </span>
              {!chatDock && (
                <BrowserIconAction
                  type="button"
                  variant="text"
                  label={pinActive ? text.outlineUnpin : text.outlinePin}
                  pressed={pinActive}
                  icon={<Pin aria-hidden="true" />}
                  onActivate={(event) => {
                    if (event.isTrusted) pin(!pinActive);
                  }}
                />
              )}
            </div>
            <WaitingLine count={waiting} />
            {rows()}
          </div>
        )}
      </nav>
    );
    if (!besideChat) return outline;
    if (column)
      return (
        <>
          <div
            ref={anchor}
            className="page-outline"
            data-placeholder=""
            data-strip=""
            aria-hidden
          />
          {createPortal(<div className="page-outline-slot">{outline}</div>, column)}
        </>
      );
    return (
      <>
        <div
          ref={anchor}
          className={slot ? 'page-outline' : undefined}
          hidden={!slot}
          data-strip=""
          data-placeholder=""
          aria-hidden
        />
        {slot ? createPortal(outline, slot) : outline}
      </>
    );
  }
  const contents = expanded && (
    <>
      <WaitingLine count={waiting} />
      {rows()}
    </>
  );
  return (
    <nav className="page-outline" aria-label={text.pageOutline} ref={nav}>
      <button
        ref={toggle}
        type="button"
        className="page-outline-toggle"
        aria-label={compact && !phone ? text.outline : undefined}
        aria-expanded={expanded}
        data-pointer={pointer || undefined}
        onPointerDown={() => setPointer(true)}
        onKeyDown={(event) => {
          if (event.key === 'Enter' || event.key === ' ') setPointer(false);
        }}
        onBlur={() => setPointer(false)}
        onClick={() => {
          if (menu) {
            setMenuOpen(!menuOpen);
            return;
          }
          const next = !expanded;
          setPreference(next);
          try {
            localStorage.setItem('tmt:colab:outline', next ? 'open' : 'closed');
          } catch {
            /* The page stays usable without storage. */
          }
        }}
      >
        <List className="page-outline-icon" aria-hidden="true" />
        <AgentDot agent={first} />
        <span className="page-outline-desktop">{text.outline}</span>
        <span className="page-outline-phone">{headings[current]?.title}</span>
        {/* The phone bar says where the reader is: on a page of counted sections, the current
            section's progress (#6953); on any other page, the heading's place in the list. */}
        <span className="page-outline-count">
          {hasSections ? (
            <PhoneProgress
              section={bySection.get(headings[current]?.id ?? '')}
              count={byCount.get(headings[current]?.id ?? '')}
            />
          ) : (
            <>
              {current + 1} / {headings.length}
            </>
          )}
        </span>
        <ChevronDown className="page-outline-chevron" data-expanded={expanded} aria-hidden="true" />
      </button>
      {phoneMenu && expanded ? <div className="page-outline-phone-menu">{contents}</div> : contents}
    </nav>
  );
}

/** How many of the page's questions wait on the reader (#6997), under the outline's title row. */
function WaitingLine({ count }: { count: number }) {
  if (!count) return null;
  return (
    <p className="page-outline-waiting">
      <span className="page-outline-ask" aria-hidden="true">
        ?
      </span>
      {text.sections.questionsWaiting(count)}
    </p>
  );
}

/** The current section's bar and count in the phone bar (#6953, continuous since #6997); a plain
 * heading has neither. Past the 64-section contract cap, a heading still shows its plain count
 * without computed-state colour (#7108). */
function PhoneProgress({
  section,
  count,
}: {
  section?: SectionSummary;
  count?: OutlineSectionCount;
}) {
  if (!section) {
    if (!count || count.total === 0) return null;
    return (
      <>
        <BrowserProgressBar size="s" share={count.done / count.total} />
        <span>
          {count.done}/{count.total}
        </span>
      </>
    );
  }
  const view = sectionProgress(section);
  return (
    <>
      <QuestionChip count={view.questions} />
      {section.total > 0 && <BrowserProgressBar size="s" share={view.share} tone={view.tone} />}
      {view.short && <span data-tone={view.tone}>{view.short}</span>}
    </>
  );
}

/** A section's waiting questions (#6997): "? 1" in the waiting tone, named in words. */
function QuestionChip({ count }: { count: number }) {
  if (!count) return null;
  return (
    <span className="page-outline-questions" title={text.sections.questionsWaiting(count)}>
      <span aria-hidden="true">{text.sections.questionChip(count)}</span>
      <span className="tmt-ui-visually-hidden">{text.sections.questionsWaiting(count)}</span>
    </span>
  );
}

/** The strip's ticks in order, a topic's with its sub-headings' in one group (#7243). */
function stripGroups<Heading extends TopicItem>(headings: readonly Heading[]) {
  const members = topicMembers(headings);
  const groups: { topic?: string; items: { heading: Heading; index: number }[] }[] = [];
  headings.forEach((heading, index) => {
    const topic = members.get(heading.id);
    const last = groups.at(-1);
    if (last && topic && last.topic === topic) last.items.push({ heading, index });
    else groups.push({ ...(topic && { topic }), items: [{ heading, index }] });
  });
  return groups;
}

/** The mark of an agent in a section. It takes no room, so no title moves when it comes or goes. */
function AgentDot({ agent }: { agent?: OutlineAgent }) {
  if (!agent) return null;
  return (
    <span className="page-outline-agent" data-agent={agent.state} style={agentInk(agent)}>
      <span className="tmt-ui-visually-hidden">
        {agent.state === 'working'
          ? agent.names.map(text.blockLock.title).join(', ')
          : `${text.updatedJustNow} · ${agent.names.join(', ')}`}
      </span>
    </span>
  );
}

/** One outline row: the title, the section's bar and its count; a plain heading has only its title
 * (#6953, continuous since #6997). Rows past the 64-section contract cap show their plain bar and
 * `done/total` count with no computed-state colour (#7108). */
function OutlineRow({
  title,
  topic,
  section,
  count,
}: {
  title: string;
  topic?: boolean;
  section?: SectionSummary;
  count?: OutlineSectionCount;
}) {
  // A topic's row carries the Topic chip before its title (#7243).
  const chip = topic && (
    <span className="page-outline-topic-chip tmt-ui-chip">
      <span className="tmt-ui-chip-label">{text.topic.chip}</span>
    </span>
  );
  if (!section) {
    if (!count || count.total === 0)
      return (
        <>
          {chip}
          <span className="page-outline-title">{title}</span>
        </>
      );
    return (
      <>
        {chip}
        <span className="page-outline-title">{title}</span>
        <BrowserProgressBar size="s" share={count.done / count.total} />
        <span className="page-outline-section-count">
          {count.done}/{count.total}
        </span>
      </>
    );
  }
  const view = sectionProgress(section);
  return (
    <>
      {chip}
      <span className="page-outline-title">{title}</span>
      <QuestionChip count={view.questions} />
      {section.total > 0 && <BrowserProgressBar size="s" share={view.share} tone={view.tone} />}
      {view.short && (
        <span className="page-outline-section-count" data-tone={view.tone} title={view.word}>
          {view.short}
          {view.short !== view.word && (
            <span className="tmt-ui-visually-hidden">, {view.word}</span>
          )}
        </span>
      )}
    </>
  );
}

/** The strip's mark for one heading (#6953): a short bar filled to the section's share, in its tone
 * when it waits or is blocked; a plain heading is a thin rule. A level-3 heading's bar is shorter. */
function OutlineBar({
  index,
  level,
  topic,
  section,
  count,
  current,
  visible,
  agent,
}: {
  index: number;
  level: number;
  /** A topic H2's tick is thick and long (#7243). */
  topic?: boolean;
  section?: SectionSummary;
  count?: OutlineSectionCount;
  current: boolean;
  visible: boolean;
  agent?: OutlineAgent;
}) {
  const view = section && sectionProgress(section);
  const share = view ? view.share : count && count.total > 0 ? count.done / count.total : undefined;
  return (
    <span
      className="page-outline-bar"
      data-outline-index={index}
      data-level={level}
      data-topic={topic ? '' : undefined}
      data-plain={share === undefined ? '' : undefined}
      data-tone={view?.tone}
      data-current={current ? '' : undefined}
      data-visible={visible ? '' : undefined}
      data-agent={agent?.state}
      style={
        {
          ...(share !== undefined && { '--page-outline-share': `${share * 100}%` }),
          ...agentInk(agent),
        } as CSSProperties
      }
      aria-hidden="true"
    >
      {/* A section waiting on the reader carries a "?" beside its tick (#6997). */}
      {view?.questions ? <span className="page-outline-ask">?</span> : null}
    </span>
  );
}

/** Whether more of a scroller is above or below its visible part (#7108). */
function fadeOf(node: HTMLElement) {
  return scrollEdgeFade({
    scrollTop: node.scrollTop,
    clientHeight: node.clientHeight,
    scrollHeight: node.scrollHeight,
  });
}

/** Keep a scroller's fades current as it resizes or scrolls; the returned function stops. */
function watchFade(
  node: HTMLElement,
  set: (fade: { moreTop: boolean; moreBottom: boolean }) => void,
) {
  const measure = () => set(fadeOf(node));
  const observer = new ResizeObserver(measure);
  observer.observe(node);
  node.addEventListener('scroll', measure, { passive: true });
  measure();
  return () => {
    observer.disconnect();
    node.removeEventListener('scroll', measure);
  };
}
