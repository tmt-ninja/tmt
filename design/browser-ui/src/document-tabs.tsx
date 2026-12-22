import { useLayoutEffect, useRef, useState, type KeyboardEvent } from 'react';
import { Check, ChevronDown, FileText, Layers, LoaderCircle, UsersRound, X } from 'lucide-react';
import { BrowserAvatar } from './avatar.js';
import { browserUiClasses } from './static.js';

/** Its own entry (`document-tabs.css`), like the tree: the shared stylesheet carries none of it. */
const c = {
  tabs: 'tmt-ui-document-tabs',
  row: 'tmt-ui-document-tabs-row',
  tab: 'tmt-ui-document-tab',
  tabTitle: 'tmt-ui-document-tab-title',
  tabClose: 'tmt-ui-document-tab-close',
  tabSync: 'tmt-ui-document-tab-sync',
  tabIcon: 'tmt-ui-document-tab-icon',
  more: 'tmt-ui-document-tabs-more',
  list: 'tmt-ui-document-tabs-list',
  scrim: 'tmt-ui-document-tabs-scrim',
  sheet: 'tmt-ui-document-tabs-sheet',
  sheetHead: 'tmt-ui-document-tabs-sheet-head',
  visuallyHidden: browserUiClasses.visuallyHidden,
} as const;

/** One open page. */
export interface BrowserDocumentTab {
  id: string;
  title: string;
  /** What the page is: a plain page (the default), a team's Work page or an agent's own page. */
  kind?: 'page' | 'team' | 'agent';
  /** The page needs the reader: an attention dot on the tab. */
  attention?: boolean;
  /** Showing its last frame while it connects again: a small sync ring. */
  syncing?: boolean;
}

/** The words a tab strip says; English unless a page in another language gives its own. */
export interface BrowserDocumentTabsWords {
  close(title: string): string;
  more(count: number): string;
  /** The phone's count button and its sheet's heading. */
  count(count: number): string;
  closeOthers: string;
  needsYou: string;
}

const ENGLISH: BrowserDocumentTabsWords = {
  close: (title) => `Close ${title}`,
  more: (count) => `${count} more ${count === 1 ? 'tab' : 'tabs'}`,
  count: (count) => `${count} ${count === 1 ? 'tab' : 'tabs'}`,
  closeOthers: 'Close others',
  needsYou: 'needs you',
};

/** What a tab's width depends on. */
const measureKey = (tab: BrowserDocumentTab) =>
  [tab.id, tab.title, tab.kind, tab.attention, tab.syncing].join('\n');

/** A tab's mark: the agent's avatar, or a team or page icon. */
function TabIcon({ tab }: { tab: BrowserDocumentTab }) {
  if (tab.kind === 'agent')
    return <BrowserAvatar name={tab.title} kind="agent" size="s" decorative />;
  const Icon = tab.kind === 'team' ? UsersRound : FileText;
  return <Icon className={c.tabIcon} aria-hidden="true" />;
}

/** The room the overflow button takes, the gap after each tab, and the row's own edges, in px
 * (`document-tabs.css`). */
export const DOCUMENT_TABS_MORE_WIDTH = 72;
const TAB_GAP = 2;
const ROW_EDGES = 6;
/** A tab not drawn yet, or in a page that lays nothing out. */
export const DOCUMENT_TAB_WIDTH = 168;

/** A strip this narrow draws one count button instead (a phone). */
export const documentTabsCompact = (width: number) => width < 392;

/**
 * Which tabs a strip of `width` px draws, in order, and which go to the overflow list: as many as
 * fit beside the overflow button, never wrapping. The current tab is always drawn, in the last place
 * if it would otherwise be in the list (storyboard tabs v2, frame 3).
 */
export function documentTabsLayout(
  tabs: readonly BrowserDocumentTab[],
  current: string | undefined,
  width: number,
  widthOf: (tab: BrowserDocumentTab) => number = () => DOCUMENT_TAB_WIDTH,
): { shown: BrowserDocumentTab[]; hidden: BrowserDocumentTab[] } {
  const taken = (list: readonly BrowserDocumentTab[]) =>
    list.reduce((sum, tab) => sum + widthOf(tab) + TAB_GAP, ROW_EDGES);
  if (taken(tabs) <= width) return { shown: [...tabs], hidden: [] };
  const own = tabs.find((tab) => tab.id === current);
  let shown: BrowserDocumentTab[] = [];
  for (let count = tabs.length - 1; count > 0; count -= 1) {
    const first = tabs.slice(0, count);
    shown = own && !first.includes(own) ? [...first.slice(0, -1), own] : first;
    if (taken(shown) + DOCUMENT_TABS_MORE_WIDTH <= width) break;
  }
  return { shown, hidden: tabs.filter((tab) => !shown.includes(tab)) };
}

export interface BrowserDocumentTabsProps {
  tabs: readonly BrowserDocumentTab[];
  current?: string;
  /** The strip's accessible name, such as "Open pages". */
  label: string;
  onSelect(id: string): void;
  onClose(id: string): void;
  /** Close every tab but this one; available in both lists. */
  onCloseOthers?(id: string): void;
  words?: BrowserDocumentTabsWords;
}

/**
 * Document tabs (#7522): the pages open in this window, one row that never wraps. Tabs that do not
 * fit wait in a "+N" list; the current one is always on the row. Left and Right move between tabs,
 * Home and End go to the ends, Enter or Space opens one, Delete closes it. Drawing only: the host
 * owns which pages are open, which is current and what each one's attention is.
 */
export function BrowserDocumentTabs({
  tabs,
  current,
  label,
  onSelect,
  onClose,
  onCloseOthers,
  words = ENGLISH,
}: BrowserDocumentTabsProps) {
  const strip = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(Infinity);
  const [listOpen, setListOpen] = useState(false);
  useLayoutEffect(() => {
    const node = strip.current;
    if (!node) return;
    const measure = () => setWidth(node.clientWidth);
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    measure();
    return () => observer.disconnect();
  }, []);
  // Each tab is as wide as its title needs. One not measured yet is drawn once, before the browser
  // paints, and then takes its place on the row or in the list.
  const [widths, setWidths] = useState<ReadonlyMap<string, number>>(new Map());
  const compact = documentTabsCompact(width);
  const unmeasured = !compact && tabs.some((tab) => !widths.has(measureKey(tab)));
  const { shown, hidden } = unmeasured
    ? { shown: [...tabs], hidden: [] }
    : documentTabsLayout(tabs, current, width, (tab) => widths.get(measureKey(tab))!);
  useLayoutEffect(() => {
    if (!unmeasured) return;
    const drawn = [...strip.current!.querySelectorAll<HTMLElement>('[data-document-tab]')];
    setWidths(
      new Map(
        tabs.map((tab) => [
          measureKey(tab),
          drawn.find((node) => node.dataset.documentTab === tab.id)?.offsetWidth ||
            DOCUMENT_TAB_WIDTH,
        ]),
      ),
    );
  }, [unmeasured, tabs]);
  useLayoutEffect(() => {
    // Titles drawn before the page's own font arrived are measured again.
    let held = true;
    const fonts = strip.current?.ownerDocument.fonts;
    if (fonts?.status === 'loading') void fonts.ready.then(() => held && setWidths(new Map()));
    return () => {
      held = false;
    };
  }, []);
  const trigger = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLElement>(null);
  const canExpand = compact || hidden.length > 0;
  useLayoutEffect(() => {
    if (!listOpen) return;
    if (!canExpand) {
      setListOpen(false);
      return;
    }
    const owner = strip.current!.ownerDocument;
    const outside = (event: PointerEvent) => {
      const path = event.composedPath();
      if (!path.includes(trigger.current!) && !path.includes(panel.current!)) setListOpen(false);
    };
    const escape = (event: globalThis.KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      event.preventDefault();
      setListOpen(false);
      trigger.current?.focus();
    };
    owner.addEventListener('pointerdown', outside, true);
    owner.addEventListener('keydown', escape);
    return () => {
      owner.removeEventListener('pointerdown', outside, true);
      owner.removeEventListener('keydown', escape);
    };
  }, [listOpen, canExpand]);
  const [focused, setFocused] = useState(current);
  const tabbable = shown.some((tab) => tab.id === focused) ? focused : (current ?? shown[0]?.id);
  const focus = (id: string | undefined) => {
    if (id === undefined) return;
    setFocused(id);
    [...(strip.current?.querySelectorAll<HTMLElement>('[data-document-tab]') ?? [])]
      .find((tab) => tab.dataset.documentTab === id)
      ?.focus();
  };
  // Closing a row takes its focused button away: the row that takes its place gets the focus, or
  // what is left of the strip when the list went with it (#8746).
  const closed = useRef<{ id: string; at: number } | undefined>(undefined);
  useLayoutEffect(() => {
    const gone = closed.current;
    if (!gone || tabs.some((tab) => tab.id === gone.id)) return;
    closed.current = undefined;
    const owner = strip.current!.ownerDocument;
    if (owner.activeElement && owner.activeElement !== owner.body) return;
    const rows = panel.current?.querySelectorAll<HTMLElement>('[data-document-row]');
    const row = rows?.[Math.min(gone.at, rows.length - 1)];
    if (row) row.querySelector<HTMLElement>(':scope > button:last-of-type')!.focus();
    else if (trigger.current) trigger.current.focus();
    else focus(tabbable);
  });
  const closeRow = (id: string, at: number) => {
    closed.current = { id, at };
    onClose(id);
  };
  const keydown = (event: KeyboardEvent<HTMLDivElement>) => {
    const at = shown.findIndex((tab) => tab.id === tabbable);
    if (at < 0) return;
    let next: string | undefined;
    if (event.key === 'ArrowRight') next = shown[Math.min(at + 1, shown.length - 1)]!.id;
    else if (event.key === 'ArrowLeft') next = shown[Math.max(at - 1, 0)]!.id;
    else if (event.key === 'Home') next = shown[0]!.id;
    else if (event.key === 'End') next = shown.at(-1)!.id;
    else if (event.key === 'Enter' || event.key === ' ') onSelect(shown[at]!.id);
    else if (event.key === 'Delete') {
      next = (shown[at + 1] ?? shown[at - 1])?.id;
      onClose(shown[at]!.id);
    } else return;
    event.preventDefault();
    focus(next);
  };
  const attention = hidden.some((tab) => tab.attention);
  const closeOthers = onCloseOthers && current !== undefined && tabs.length > 1 && (
    <button type="button" onClick={() => onCloseOthers(current)}>
      <X aria-hidden="true" />
      {words.closeOthers}
    </button>
  );
  const row = (tab: BrowserDocumentTab, at: number) => (
    <li key={tab.id} data-document-row="" aria-current={tab.id === current ? 'page' : undefined}>
      <button
        type="button"
        onClick={() => {
          setListOpen(false);
          onSelect(tab.id);
        }}
      >
        <TabIcon tab={tab} />
        <span className={c.tabTitle}>{tab.title}</span>
        {tab.attention && <span className="tmt-ui-attention-dot" aria-hidden="true" />}
      </button>
      {tab.id === current ? (
        <Check className={c.tabIcon} aria-hidden="true" />
      ) : (
        <button
          type="button"
          className={c.tabClose}
          aria-label={words.close(tab.title)}
          onClick={() => closeRow(tab.id, at)}
        >
          <X aria-hidden="true" />
        </button>
      )}
    </li>
  );
  if (compact)
    return (
      <div className={c.tabs} ref={strip} data-compact="">
        <div className={c.more}>
          <button
            type="button"
            aria-expanded={listOpen}
            ref={trigger}
            aria-label={words.count(tabs.length)}
            onClick={() => setListOpen((open) => !open)}
          >
            <Layers aria-hidden="true" />
            {tabs.length}
            {tabs.some((tab) => tab.attention) && (
              <span className="tmt-ui-attention-dot" aria-hidden="true" />
            )}
          </button>
        </div>
        {listOpen && (
          <>
            <div className={c.scrim} aria-hidden="true" />
            <div
              ref={(node) => {
                panel.current = node;
              }}
              className={c.sheet}
              role="dialog"
              aria-label={words.count(tabs.length)}
            >
              <div className={c.sheetHead}>
                <strong>{words.count(tabs.length)}</strong>
                {closeOthers}
              </div>
              <ul className={c.list}>{tabs.map(row)}</ul>
            </div>
          </>
        )}
      </div>
    );
  return (
    <div className={c.tabs} ref={strip}>
      <div className={c.row}>
        <div role="tablist" aria-label={label} onKeyDown={keydown}>
          {shown.map((tab) => (
            <div
              key={tab.id}
              className={c.tab}
              role="tab"
              data-document-tab={tab.id}
              aria-selected={tab.id === current}
              tabIndex={tab.id === tabbable ? 0 : -1}
              title={tab.title}
              onFocus={() => setFocused(tab.id)}
              onClick={() => onSelect(tab.id)}
            >
              {tab.syncing ? (
                <LoaderCircle className={c.tabSync} aria-hidden="true" />
              ) : (
                <TabIcon tab={tab} />
              )}
              <span className={c.tabTitle} data-title={tab.title}>
                {tab.title}
              </span>
              {tab.attention && (
                <>
                  <span className="tmt-ui-attention-dot" aria-hidden="true" />
                  <span className={c.visuallyHidden}>{words.needsYou}</span>
                </>
              )}
              <button
                type="button"
                className={c.tabClose}
                tabIndex={-1}
                aria-label={words.close(tab.title)}
                onClick={(event) => {
                  event.stopPropagation();
                  onClose(tab.id);
                }}
              >
                <X aria-hidden="true" />
              </button>
            </div>
          ))}
        </div>
        {hidden.length > 0 && (
          <div className={c.more}>
            <button
              type="button"
              aria-expanded={listOpen}
              ref={trigger}
              aria-label={words.more(hidden.length)}
              onClick={() => setListOpen((open) => !open)}
            >
              +{hidden.length}
              {attention && <span className="tmt-ui-attention-dot" aria-hidden="true" />}
              <ChevronDown aria-hidden="true" />
            </button>
            {listOpen && (
              <ul
                ref={(node) => {
                  panel.current = node;
                }}
                className={c.list}
                aria-label={words.more(hidden.length)}
              >
                {hidden.map(row)}
                {closeOthers && <li>{closeOthers}</li>}
              </ul>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
