import { useLayoutEffect, useRef, useState, type KeyboardEvent } from 'react';
import {
  Check,
  ChevronDown,
  Ellipsis,
  FileText,
  Layers,
  LoaderCircle,
  Plus,
  UsersRound,
  X,
} from 'lucide-react';
import { BrowserAvatar } from './avatar.js';
import { orderAfterMove, useTabDrag } from './document-tabs-order.js';
import { BrowserMenu } from './menu.js';
import { browserUiClasses } from './static.js';

/** Its own entry (`document-tabs.css`), like the tree: the shared stylesheet carries none of it. */
const c = {
  tabs: 'tmt-ui-document-tabs',
  row: 'tmt-ui-document-tabs-row',
  tab: 'tmt-ui-document-tab',
  tabTitle: 'tmt-ui-document-tab-title',
  tabClose: 'tmt-ui-document-tab-close',
  tabMark: 'tmt-ui-document-tab-mark',
  tabSync: 'tmt-ui-document-tab-sync',
  tabIcon: 'tmt-ui-document-tab-icon',
  tabEmoji: 'tmt-ui-document-tab-emoji',
  more: 'tmt-ui-document-tabs-more',
  add: 'tmt-ui-document-tabs-add',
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
  /** The page's own icon, one emoji, in place of its kind's. */
  icon?: string;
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

const onButton = (event: { target: EventTarget }) =>
  (event.target as Element).closest('button') !== null;

/** A tab's mark: the agent's avatar, or a team or page icon. */
function TabIcon({ tab }: { tab: BrowserDocumentTab }) {
  if (tab.icon)
    return (
      <span className={`${c.tabIcon} ${c.tabEmoji}`} aria-hidden="true">
        {tab.icon}
      </span>
    );
  if (tab.kind === 'agent')
    return <BrowserAvatar name={tab.title} kind="agent" size="s" decorative />;
  const Icon = tab.kind === 'team' ? UsersRound : FileText;
  return <Icon className={c.tabIcon} aria-hidden="true" />;
}

/** The room the overflow button takes, the gap after each tab, and the row's own edges, in px
 * (`document-tabs.css`). */
export const DOCUMENT_TABS_MORE_WIDTH = 72;
/** The "+" and its gap. */
export const DOCUMENT_TABS_ADD_WIDTH = 28;
const TAB_GAP = 2;
const ROW_EDGES = 6;
/** The widest a tab gets, and the narrowest before the rest wait in the list. */
export const DOCUMENT_TAB_MAX_WIDTH = 184;
export const DOCUMENT_TAB_MIN_WIDTH = 144;

/** A strip this narrow draws one count button instead, always on a phone. In a wider window a lone tab
 * stays a tab where it fits, as beside a side panel. */
export const documentTabsCompact = (width: number, count: number, phone: boolean) =>
  width < 392 &&
  (phone ||
    count > 1 ||
    width < ROW_EDGES + DOCUMENT_TAB_MIN_WIDTH + TAB_GAP + DOCUMENT_TABS_ADD_WIDTH);

/**
 * Which tabs a strip of `width` px draws, in order, which go to the overflow list, and how wide each
 * drawn tab is. All are equally wide, and only the number of tabs and the strip's width say how wide
 * (#8815): never a title, a mark or which tab is chosen, so none of those moves a tab. `guest` is the
 * tab called from the list, which has the last place on the row.
 */
export function documentTabsLayout(
  tabs: readonly BrowserDocumentTab[],
  guest: string | undefined,
  width: number,
): { shown: BrowserDocumentTab[]; hidden: BrowserDocumentTab[]; tabWidth: number } {
  const room = width - ROW_EDGES;
  const fit = (space: number) =>
    Math.max(1, Math.floor(space / (DOCUMENT_TAB_MIN_WIDTH + TAB_GAP)));
  const all = fit(room) >= tabs.length;
  const space = all ? room : room - DOCUMENT_TABS_MORE_WIDTH;
  const count = all ? tabs.length : Math.min(fit(space), tabs.length - 1);
  const tabWidth = Math.max(
    DOCUMENT_TAB_MIN_WIDTH,
    Math.min(DOCUMENT_TAB_MAX_WIDTH, Math.floor(space / Math.max(1, count)) - TAB_GAP),
  );
  const shown = tabs.slice(0, count);
  const called = tabs.find((tab) => tab.id === guest);
  if (called && !shown.includes(called)) shown.splice(-1, 1, called);
  return { shown, hidden: tabs.filter((tab) => !shown.includes(tab)), tabWidth };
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
  /** A "+" after the tabs, and the sheet's first row on a phone. `opener` takes the focus back. */
  add?: { label: string; onAdd(opener: HTMLElement): void };
  /** Tabs take another order (#8819): by dragging, by Ctrl+Shift+Left and Right on a focused tab,
   * and by each listed row's menu. `onOrder` gets every tab in the new order. */
  order?: {
    onOrder(ids: string[]): void;
    up: string;
    down: string;
    /** The row menu's name. */
    actions(title: string): string;
    /** Said once a tab has moved. */
    moved(title: string, place: number, count: number): string;
  };
  words?: BrowserDocumentTabsWords;
}

/**
 * Document tabs (#7522): the pages open in this window, one row that never wraps, every tab equally
 * wide. Tabs that do not fit wait in a "+N" list; the current one is always on the row. The only tab
 * cannot be closed while its page is on screen. Left and Right move between tabs, Home and End go to
 * the ends, Enter or Space opens one, Delete closes it. Drawing only: the host owns which pages are
 * open, which is current and what each one's attention is.
 */
export function BrowserDocumentTabs({
  tabs: given,
  current,
  label,
  onSelect,
  onClose,
  onCloseOthers,
  add,
  order,
  words = ENGLISH,
}: BrowserDocumentTabsProps) {
  const strip = useRef<HTMLDivElement>(null);
  // The host takes a new order in its own time; until it has, the tabs stand as they were let go.
  const givenIds = given.map((tab) => tab.id);
  const [held, setHeld] = useState<{ was: string; ids: readonly string[] }>();
  const tabs =
    held?.was === givenIds.join()
      ? held.ids.map((id) => given.find((tab) => tab.id === id)!)
      : given;
  // Only until the host answers: an address that comes back to the old order means it.
  const givenOrder = givenIds.join();
  useLayoutEffect(() => setHeld(undefined), [givenOrder]);
  const [said, setSaid] = useState('');
  const arrange = (ids: string[], id: string) => {
    if (!order || ids.join() === tabs.map((tab) => tab.id).join()) return;
    setHeld({ was: givenIds.join(), ids });
    const title = tabs.find((tab) => tab.id === id)!.title;
    setSaid(order.moved(title, ids.indexOf(id) + 1, ids.length));
    order.onOrder(ids);
  };
  const [width, setWidth] = useState(Infinity);
  const [phone, setPhone] = useState(false);
  const [listOpen, setListOpen] = useState(false);
  useLayoutEffect(() => {
    const node = strip.current;
    if (!node) return;
    const measure = () => {
      setWidth(node.clientWidth);
      setPhone(node.ownerDocument.defaultView!.innerWidth <= 640);
    };
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    measure();
    return () => observer.disconnect();
  }, []);
  // An open sheet stays when all tabs but one were closed in it.
  const compact = documentTabsCompact(width, listOpen ? Infinity : tabs.length, phone);
  // The tab last called from the list keeps the row's last place when another one is chosen, so
  // choosing a tab on the row changes nothing else there.
  const [called, setCalled] = useState(current);
  const room = width - (add ? DOCUMENT_TABS_ADD_WIDTH : 0);
  let layout = documentTabsLayout(tabs, called, room);
  if (current !== undefined && layout.hidden.some((tab) => tab.id === current)) {
    setCalled(current);
    layout = documentTabsLayout(tabs, current, room);
  }
  const { shown, hidden, tabWidth } = layout;
  const rowIds = shown.map((tab) => tab.id);
  const toPlace = (id: string, place: number) =>
    arrange(
      orderAfterMove(
        tabs.map((tab) => tab.id),
        rowIds,
        id,
        place,
      ),
      id,
    );
  const { drag, press, shift, wasDrag } = useTabDrag(rowIds, tabWidth + TAB_GAP, toPlace);
  /** The tab a mouse press has chosen; the click of the same press chooses nothing. */
  const pressed = useRef<string | undefined>(undefined);
  const trigger = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLElement>(null);
  const canExpand = compact || hidden.length > 0;
  const closable = tabs.length > 1 || current === undefined;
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
      // The button may go with its sheet; a lone tab then takes the focus.
      chosen.current = current;
    };
    owner.addEventListener('pointerdown', outside, true);
    owner.addEventListener('keydown', escape);
    return () => {
      owner.removeEventListener('pointerdown', outside, true);
      owner.removeEventListener('keydown', escape);
    };
  }, [listOpen, canExpand, current]);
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
  // what is left of the strip when the list went with it (#8746). A tab closed on the strip, which
  // has no place in the list, leaves it to the chosen one.
  const closed = useRef<{ id: string; at?: number } | undefined>(undefined);
  useLayoutEffect(() => {
    const gone = closed.current;
    if (!gone || tabs.some((tab) => tab.id === gone.id)) return;
    closed.current = undefined;
    const owner = strip.current!.ownerDocument;
    if (owner.activeElement && owner.activeElement !== owner.body) return;
    if (gone.at === undefined) return compact ? trigger.current?.focus() : focus(tabbable);
    const rows = panel.current?.querySelectorAll<HTMLElement>('[data-document-row]');
    const row = rows?.[Math.min(gone.at, rows.length - 1)];
    if (row) row.querySelector<HTMLElement>(':scope > button:last-of-type')!.focus();
    else if (trigger.current) trigger.current.focus();
    else focus(tabbable);
  });
  // A page chosen in the list takes the list, and the focus in it, away: its tab gets the focus once
  // it is on screen, or a phone's button at once.
  const chosen = useRef<string | undefined>(undefined);
  useLayoutEffect(() => {
    if (chosen.current === undefined || (!compact && chosen.current !== current)) return;
    chosen.current = undefined;
    const owner = strip.current!.ownerDocument;
    if (owner.activeElement && owner.activeElement !== owner.body) return;
    if (compact) trigger.current?.focus();
    else focus(current);
  });
  const close = (id: string, at?: number) => {
    closed.current = { id, at };
    onClose(id);
  };
  const keydown = (event: KeyboardEvent<HTMLDivElement>) => {
    const at = shown.findIndex((tab) => tab.id === tabbable);
    if (at < 0) return;
    let next: string | undefined;
    const aside = event.key === 'ArrowLeft' ? -1 : event.key === 'ArrowRight' ? 1 : 0;
    if (order && aside && event.ctrlKey && event.shiftKey) {
      event.preventDefault();
      if (shown[at + aside]) toPlace(shown[at]!.id, at + aside);
      return;
    }
    if (event.key === 'ArrowRight') next = shown[Math.min(at + 1, shown.length - 1)]!.id;
    else if (event.key === 'ArrowLeft') next = shown[Math.max(at - 1, 0)]!.id;
    else if (event.key === 'Home') next = shown[0]!.id;
    else if (event.key === 'End') next = shown.at(-1)!.id;
    else if (event.key === 'Enter' || event.key === ' ') onSelect(shown[at]!.id);
    else if (event.key === 'Delete' && closable) {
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
          chosen.current = tab.id;
          onSelect(tab.id);
        }}
      >
        <TabIcon tab={tab} />
        <span className={c.tabTitle}>{tab.title}</span>
        {tab.attention && <span className="tmt-ui-attention-dot" aria-hidden="true" />}
      </button>
      {order && tabs.length > 1 && (
        <BrowserMenu
          label={order.actions(tab.title)}
          icon={<Ellipsis aria-hidden="true" />}
          items={[
            { key: 'up', label: order.up, disabled: tabs[0] === tab },
            { key: 'down', label: order.down, disabled: tabs.at(-1) === tab },
          ]}
          onSelect={(key) => {
            const ids = tabs.map((one) => one.id);
            const from = ids.indexOf(tab.id);
            ids.splice(from, 1);
            ids.splice(from + (key === 'up' ? -1 : 1), 0, tab.id);
            arrange(ids, tab.id);
          }}
        />
      )}
      {tab.id === current ? (
        <Check className={c.tabIcon} aria-hidden="true" />
      ) : (
        <button
          type="button"
          className={c.tabClose}
          aria-label={words.close(tab.title)}
          onClick={() => close(tab.id, at)}
        >
          <X aria-hidden="true" />
        </button>
      )}
    </li>
  );
  const announced = order && (
    <span role="status" className={c.visuallyHidden}>
      {said}
    </span>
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
        {announced}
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
              <ul className={c.list}>
                {add && (
                  <li>
                    <button
                      type="button"
                      onClick={() => {
                        // The sheet goes; its button has the focus when the search takes it.
                        trigger.current!.focus();
                        setListOpen(false);
                        add.onAdd(trigger.current!);
                      }}
                    >
                      <Plus aria-hidden="true" />
                      <span className={c.tabTitle}>{add.label}</span>
                    </button>
                  </li>
                )}
                {tabs.map(row)}
              </ul>
            </div>
          </>
        )}
      </div>
    );
  return (
    <div className={c.tabs} ref={strip}>
      {announced}
      <div className={c.row}>
        <div role="tablist" aria-label={label} onKeyDown={keydown}>
          {shown.map((tab, at) => (
            <div
              key={tab.id}
              className={c.tab}
              style={{
                width: tabWidth,
                transform: shift(at) ? `translateX(${shift(at)}px)` : undefined,
              }}
              data-drag={drag && (at === drag.from ? 'held' : 'beside')}
              aria-keyshortcuts={order && 'Control+Shift+ArrowLeft Control+Shift+ArrowRight'}
              role="tab"
              data-document-tab={tab.id}
              aria-selected={tab.id === current}
              tabIndex={tab.id === tabbable ? 0 : -1}
              title={tab.title}
              onFocus={() => setFocused(tab.id)}
              // A mouse chooses on its press, as a browser's tabs do, and a drag moves the chosen tab; a
              // finger may still be scrolling.
              onPointerDown={(event) => {
                pressed.current = undefined;
                if (event.pointerType === 'mouse' && event.button === 0 && !onButton(event)) {
                  pressed.current = tab.id;
                  onSelect(tab.id);
                }
                if (order) press(event, tab.id);
              }}
              onClick={(event) => {
                // The page may stay for now, or for good, while its text is not stored (#9068). A click
                // by keyboard or screen reader (detail 0) had no press, so it chooses.
                const samePress = event.detail !== 0 && pressed.current === tab.id;
                pressed.current = undefined;
                if (!wasDrag() && !samePress && tab.id !== current) onSelect(tab.id);
              }}
              onMouseDown={(event) => event.button === 1 && event.preventDefault()}
              onAuxClick={(event) => event.button === 1 && closable && close(tab.id)}
            >
              <span className={c.tabMark} data-syncing={tab.syncing || undefined}>
                <TabIcon tab={tab} />
                {tab.syncing && <LoaderCircle className={c.tabSync} aria-hidden="true" />}
              </span>
              <span className={c.tabTitle}>{tab.title}</span>
              {tab.attention && (
                <>
                  <span className="tmt-ui-attention-dot" aria-hidden="true" />
                  <span className={c.visuallyHidden}>{words.needsYou}</span>
                </>
              )}
              {closable && (
                <button
                  type="button"
                  className={c.tabClose}
                  tabIndex={-1}
                  aria-label={words.close(tab.title)}
                  onClick={(event) => {
                    event.stopPropagation();
                    close(tab.id);
                  }}
                >
                  <X aria-hidden="true" />
                </button>
              )}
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
        {add && (
          <button
            type="button"
            className={c.add}
            aria-label={add.label}
            title={add.label}
            onClick={(event) => add.onAdd(event.currentTarget)}
          >
            <Plus aria-hidden="true" />
          </button>
        )}
      </div>
    </div>
  );
}
