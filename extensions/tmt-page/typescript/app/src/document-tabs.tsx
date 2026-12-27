import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ComponentPropsWithRef,
  type KeyboardEvent,
  type MouseEvent,
} from 'react';
import { useRouter, useRouterState } from '@tanstack/react-router';
import { BrowserDocumentTabs, type BrowserDocumentTab } from '@tmt/browser-ui/document-tabs';
import '@tmt/browser-ui/document-tabs.css';
import { BrowserTopBarLead } from '@tmt/browser-ui/react';
import {
  documentIds,
  listDocuments,
  listTabValue,
  namesPlace,
  tabValue,
} from './document-search.js';
import { pageTitle } from './page-index.js';
import { useQuickSwitcher } from './quick-switcher-context.js';
import { pageLinkKey } from './page-link.js';
import { placeBack, readPlaces } from './later-blocks.js';
import { leftPages } from './left-pages.js';
import { openSearch, pageSearch } from './reading-link.js';
import { SharedTopBar } from './shared-top-bar.js';
import { text } from './strings.js';
import type { PageSummary } from './transport.js';

export const openPageId = (pathname = '') => /^\/pages\/([^/]+)$/.exec(pathname)?.[1];

/** Where in a page a link points. */
type PageHint = ReturnType<typeof pageSearch>;

interface PendingVisit {
  page: string | undefined;
  search: object;
  staying: Promise<boolean>;
}

/** The pages open as tabs beside the one on screen (#7522). The address owns the set. Only the
 * selected route's loader opens a page, so an inactive tab is a title and holds no connection. */
export interface DocumentTabs {
  /** The visit waiting for the editor to store its text, before the router changes location. */
  pending: { current: PendingVisit | undefined };
  /** The page on screen; none on Work and the page list, which show the same tabs (#8723). */
  current?: string;
  /** The page that the next ordinary visit can replace in this window. */
  preview?: string;
  togglePin?(): void;
  /** `number` sets a page apart from another open one with the same title. */
  tabs: readonly (BrowserDocumentTab & { number?: string })[];
  /** An open page tells its own title and icon, newer than the list's. */
  name(id: string, title: string, icon?: string): void;
  /** Adds a page behind what is on screen. `place` is where in it a link points. */
  openInTab(id: string, place?: PageHint): void;
  /** Shows a page: its own tab when it has one, else the current tab, else a new one. */
  open(id: string): void;
  /** Shows a page in a tab of its own, or the tab it already has; undefined when the address has no
   * room for another. */
  add(id: string): Promise<unknown> | undefined;
  close(id: string): void;
  closeOthers(): void;
  /** Puts the tabs in this order. Not a visit: Back does not undo it. */
  arrange(ids: readonly string[]): void;
}

export function useDocumentTabs(
  /** The open page, or `null` where a list or a short link's own view shows the tabs; undefined
   * where there are none. */
  current: string | null | undefined,
  pathname: string,
  search: Record<string, unknown>,
  /** The page list; undefined until it is read. */
  pages: readonly PageSummary[] | undefined,
): DocumentTabs | undefined {
  const router = useRouter();
  const opening = useRouterState({ select: (state) => state.status === 'pending' });
  const pending = useRef<PendingVisit>(undefined);
  // A link to a passage opens its tab there, the first time the reader looks at it. The address
  // holds pages only, so a reload before that opens the page at its top.
  const places = useRef(new Map<string, PageHint>());
  // A page's tab goes back to how far down the reader left it; a link to the page starts at the
  // top, and Back and Forward keep their own places (#9038).
  useEffect(() => {
    const ends = [
      router.subscribe('onBeforeLoad', ({ fromLocation, toLocation, pathChanged }) => {
        if (!pathChanged) return;
        const id = openPageId(fromLocation?.pathname);
        if (id) leftPages.note(id, { depth: window.scrollY, blocks: readPlaces() });
        // A work number is on its way to its page: a reload passes here first.
        if (!toLocation.pathname.startsWith('/short/'))
          leftPages.shown(openPageId(toLocation.pathname));
      }),
      // The router has placed the new page by now, in this same task.
      router.subscribe('onRendered', ({ toLocation }) => {
        const id = openPageId(toLocation.pathname);
        const { depth, blocks } = (id && leftPages.back(id)) || {};
        if (depth !== undefined) window.scrollTo(0, depth);
        leftPages.routed(id);
        // After a reload the page may still be on its way: it takes its place as it comes (#9599).
        const stands = blocks ? !depth || placeBack(blocks) : Math.abs(scrollY - (depth ?? 0)) < 1;
        if (id && stands) leftPages.placed(id);
      }),
    ];
    const focused = ({ target }: FocusEvent) => {
      if (target instanceof Element && !target.closest('.tmt-ui-document-tabs'))
        leftPages.elsewhere();
    };
    document.addEventListener('focusin', focused);
    return () => {
      ends.forEach((end) => end());
      document.removeEventListener('focusin', focused);
    };
  }, [router]);
  const [names, setNames] = useState<ReadonlyMap<string, { title: string; icon?: string }>>(
    new Map(),
  );
  const name = useCallback(
    (id: string, title: string, icon?: string) =>
      setNames((all) => {
        const held = all.get(id);
        return held?.title === title && held.icon === icon
          ? all
          : new Map(all).set(id, { title, icon });
      }),
    [],
  );
  // A list's address keeps the page the reader left (#8723): arriving there it still says only "the
  // open page", so it is named once, and arriving on the next page says "the open page" again.
  const [left, setLeft] = useState(current);
  // Explicitly opened tabs are kept. Only the last ordinary visit is replaceable.
  const [kept, setKept] = useState<readonly string[]>([]);
  if (current && current !== left) setLeft(current);
  const list = useMemo(() => {
    if (current !== null) return;
    const listed = listDocuments(search, left ?? undefined);
    // Work links inherit the list's address, including its replaceable slot. A sole
    // pinned page has no tabs parameter of its own, so name it on arrival too.
    if (!listed.ids.length && left && kept.includes(left))
      return { ids: [left], place: undefined, unnamed: true };
    if (listed.place && kept.includes(listed.place))
      return { ids: listed.ids, place: listed.ids.find((id) => !kept.includes(id)), unnamed: true };
    return listed;
  }, [current, search, left, kept]);
  // A short link is on its way to a page: nothing is rewritten under it.
  const settling = pathname.startsWith('/short/');
  const named =
    list?.unnamed && !settling
      ? (listTabValue(list.ids, list.place) ?? '')
      : current && namesPlace(search)
        ? (tabValue(documentIds(search, current), current) ?? '')
        : undefined;
  useEffect(() => {
    if (named === undefined) return;
    void router.navigate({
      to: pathname,
      search: { ...search, tabs: named || undefined },
      hash: true,
      state: true,
      replace: true,
      resetScroll: false,
    });
  }, [named, pathname, search, router]);
  const tabs = useMemo((): DocumentTabs | undefined => {
    if (current === undefined) return undefined;
    const { ids, place } = list ?? { ids: documentIds(search, current!), place: undefined };
    // Links can also navigate directly through the router. A new ID must never inherit
    // the previous page's pin simply because both occupied the same slot.
    const selected = current ?? place;
    const transient =
      selected && !kept.includes(selected) ? selected : ids.find((id) => !kept.includes(id));
    const retained = ids.filter((id) => id !== transient);
    const value = (next: readonly string[]) =>
      current ? tabValue(next, current) : listTabValue(next, place);
    const visitPage = (id: string, next: readonly string[], hint?: object) =>
      router.navigate({
        to: '/pages/$pageId',
        params: { pageId: id },
        search: { ...hint, tabs: tabValue(next, id) },
      });
    // Changing the set is not a visit: Back leaves the page rather than undoing it.
    const keep = (next: readonly string[]) => {
      void router.navigate({
        ...(current
          ? {
              to: '/pages/$pageId',
              params: { pageId: current },
              search: { ...pageSearch(search), ...openSearch(search), tabs: value(next) },
            }
          : { to: pathname, search: { ...search, tabs: value(next) } }),
        hash: true,
        state: true,
        replace: true,
        resetScroll: false,
      });
      // The press that began a drag may still be waiting for storage. Keep the drop even
      // on Cancel, and replace the waiting visit with one carrying the new order.
      const visit = pending.current;
      if (visit?.page && ids.includes(visit.page)) {
        if (!next.includes(visit.page)) pending.current = undefined;
        else void visitPage(visit.page, next, visit.search);
      }
    };
    const show = (id: string, next: readonly string[]) => {
      const hint = places.current.get(id);
      places.current.delete(id);
      // A passage the tab was opened for wins over where the page stood.
      leftPages.opening(id, !hint && ids.includes(id));
      return visitPage(id, next, hint);
    };
    return {
      pending,
      current: current ?? undefined,
      preview: transient,
      togglePin: current
        ? () => {
            if (current === transient) setKept(ids);
            else {
              setKept(ids.filter((id) => id !== current));
              if (ids.at(-1) !== current) keep([...ids.filter((id) => id !== current), current]);
            }
          }
        : undefined,
      name,
      tabs: ids.map((id) => {
        const page = pages?.find((item) => item.id === id);
        const fields = page?.summary?.fields;
        // A page the list does not hold may be deleted, only past its end, or still on its way; one it
        // holds may have no title read yet. None is an untitled page.
        const own = names.get(id)?.title;
        const listed = !page ? undefined : page.titleMissing ? page.workNumber : pageTitle(page);
        const title =
          (id === current ? (own ?? listed) : (listed ?? own)) ??
          (pages && !(id === current && opening) ? text.teamWork.menu.unlistedPage : text.loading);
        const same =
          page?.workNumber !== undefined &&
          ids.some((other) => {
            const beside = other !== id && pages?.find((item) => item.id === other);
            return beside && pageTitle(beside) === title;
          });
        return {
          id,
          title,
          icon: names.get(id)?.icon,
          number: same ? page.workNumber : undefined,
          kind: fields?.team ? 'team' : fields?.agent ? 'agent' : 'page',
          attention: (page?.summary?.needsYou ?? 0) > 0,
        };
      }),
      openInTab(id, hint) {
        const next = [...ids, id];
        if (id === current || (!ids.includes(id) && !value(next))) return;
        if (hint) places.current.set(id, hint);
        if (!ids.includes(id)) {
          setKept([...retained, id]);
          keep(next);
        }
      },
      open(id) {
        if (id === current) return;
        if (ids.includes(id)) {
          setKept(retained);
          void show(id, ids);
          return;
        }
        const next = [...ids.filter((held) => held !== transient), id];
        if (next.length > 1 && !tabValue(next, id)) return;
        setKept(retained);
        void show(id, next);
      },
      add(id) {
        const next = ids.includes(id) ? ids : [...ids, id];
        if (next.length > 1 && !tabValue(next, id)) return;
        setKept(ids.includes(id) ? retained : [...retained, id]);
        return show(id, next);
      },
      close(id) {
        const index = ids.indexOf(id);
        const next = ids.filter((held) => held !== id);
        places.current.delete(id);
        setKept(retained.filter((held) => held !== id));
        if (id !== current) keep(next);
        else if (next.length) void show(next[index] ?? next[index - 1], next);
      },
      closeOthers: () => {
        if (!current) return;
        setKept(current === transient ? [] : [current]);
        keep([current]);
      },
      arrange(next) {
        // The page a press has just chosen may still be loading; the new order goes with it.
        const { pathname: to, search: going } = router.latestLocation;
        const chosen = next.find((id) => id !== current && to === `/pages/${id}`);
        if (!chosen) return keep(next);
        void router.navigate({
          to: '/pages/$pageId',
          params: { pageId: chosen },
          search: { ...pageSearch(going), ...openSearch(going), tabs: tabValue(next, chosen) },
          hash: true,
          state: true,
          replace: true,
          resetScroll: false,
        });
      },
    };
  }, [current, list, pathname, search, pages, router, names, name, opening, kept]);
  // What a page was left with goes with its tab.
  useEffect(() => {
    if (tabs) leftPages.open(tabs.tabs.map((tab) => tab.id));
  }, [tabs]);
  return tabs;
}
export const DocumentTabsContext = createContext<DocumentTabs | undefined>(undefined);

// Titles and page summaries change as the strip loads. The editor needs only this stable
// reference, so those updates must not draw every block again.
export const PendingVisitContext = createContext<DocumentTabs['pending'] | undefined>(undefined);

/** A single leave decision admits only the last requested destination. A bare editor has
 * the same protection even when there is no tab strip. */
export function usePendingVisit() {
  const local = useRef<PendingVisit>(undefined);
  const pending = useContext(PendingVisitContext) ?? local;
  return async (next: { pathname: string; search: object }, decide: () => Promise<boolean>) => {
    const visit = {
      page: openPageId(next.pathname),
      search: next.search,
      staying: pending.current?.staying ?? decide(),
    };
    pending.current = visit;
    try {
      const staying = await visit.staying;
      return pending.current !== visit || staying;
    } finally {
      if (pending.current === visit) pending.current = undefined;
    }
  };
}

/** The strip shows wherever a page is open: on a page, that page's own tab at least (#8814). */
export const useDocumentStrip = () => {
  const documents = useContext(DocumentTabsContext);
  return documents && documents.tabs.length > 0 ? documents : undefined;
};

/** Tells the window's tabs the open page's own title and icon, before the page is painted. */
export function useOpenPageTitle(id: string, title: string | undefined, icon?: string) {
  const name = useContext(DocumentTabsContext)?.name;
  useLayoutEffect(() => {
    if (title !== undefined) name?.(id, title, icon);
  }, [name, id, title, icon]);
}

/** A load shorter than this shows no mark on its tab. */
const LOADING_AFTER_MS = 150;
/** The page on screen is not the chosen one yet, and has not been for a moment. */
function usePageLoading(): boolean {
  const target = useRouterState({
    select: ({ location, resolvedLocation }) =>
      location.pathname !== resolvedLocation?.pathname && location.pathname.startsWith('/pages/')
        ? location.pathname
        : undefined,
  });
  const [late, setLate] = useState<string>();
  useEffect(() => {
    if (!target) return setLate(undefined);
    const timer = setTimeout(() => setLate(target), LOADING_AFTER_MS);
    return () => clearTimeout(timer);
  }, [target]);
  return target !== undefined && late === target;
}

/** The window's one tab bar (#8815). The shell draws it beside its pages, never inside one, so a
 * page that comes, waits or goes neither adds a bar nor redraws this one. */
export function DocumentStrip() {
  const documents = useDocumentStrip();
  const shared = useContext(SharedTopBar);
  const loading = usePageLoading();
  const search = useQuickSwitcher();
  const strip = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const root = strip.current;
    if (!root) return;
    for (const tab of root.querySelectorAll<HTMLElement>('[data-document-tab]')) {
      const preview = tab.dataset.documentTab === documents?.preview;
      tab.toggleAttribute('data-preview', preview);
      tab.setAttribute('aria-description', preview ? 'Preview tab' : 'Pinned tab');
    }
  }, [documents, shared]);
  if (!documents || !shared) return null;
  return (
    <BrowserTopBarLead>
      <div className="colab-document-tabs" ref={strip}>
        <BrowserDocumentTabs
          label={text.teamWork.menu.openPages}
          current={documents.current}
          tabs={documents.tabs.map(({ number, ...tab }) => ({
            ...tab,
            syncing: loading && tab.id === documents.current,
            title: number ? `${number} · ${tab.title}` : tab.title,
          }))}
          onSelect={documents.open}
          onClose={documents.close}
          onCloseOthers={documents.closeOthers}
          order={{ onOrder: documents.arrange, ...text.teamWork.menu.tabOrder }}
          add={
            search
              ? {
                  label: text.quickSwitcher.newTab,
                  onAdd(opener) {
                    search.control.current = opener as HTMLButtonElement;
                    search.activate(documents);
                  },
                }
              : undefined
          }
        />
      </div>
    </BrowserTopBarLead>
  );
}

/** Cmd/Ctrl-click on a page link the host draws opens a tab; any other click is `otherwise`'s. */
export function useTabClick() {
  const documents = useContext(DocumentTabsContext);
  return (
    pageId: string,
    otherwise?: (event: MouseEvent<HTMLAnchorElement>) => void,
    place?: PageHint,
  ) =>
    (event: MouseEvent<HTMLAnchorElement>) => {
      const native = event.nativeEvent;
      if (
        !documents ||
        !native.isTrusted ||
        event.defaultPrevented ||
        native.button ||
        native.altKey ||
        native.shiftKey ||
        !(native.metaKey || native.ctrlKey)
      )
        return otherwise?.(event);
      event.preventDefault();
      documents.openInTab(pageId, place);
    };
}

/** The same for a page link that also handles its own keys: Cmd/Ctrl+Enter opens a tab, and
 * Shift+Enter stays the browser's new window. */
export function useTabLink() {
  const documents = useContext(DocumentTabsContext);
  const click = useTabClick();
  return (
    pageId: string,
    otherwise?: (event: MouseEvent<HTMLAnchorElement>) => void,
    place?: PageHint,
  ) => ({
    onClick: click(pageId, otherwise, place),
    onKeyDown: (event: KeyboardEvent<HTMLAnchorElement>) => {
      const { key, metaKey, ctrlKey, shiftKey, altKey, repeat, nativeEvent } = event;
      const tab = key === 'Enter' && (metaKey || ctrlKey) && !shiftKey && !altKey && !repeat;
      if (!documents || !tab || !nativeEvent.isTrusted || event.defaultPrevented)
        return pageLinkKey(event);
      event.preventDefault();
      event.stopPropagation();
      documents.openInTab(pageId, place);
    },
  });
}

/** A page link the host itself draws on an open page: a click shows the page and keeps the tabs,
 * Cmd/Ctrl-click opens a tab behind this one. Where no tabs exist (Design, a bare mount) `onOpen`
 * takes the click, or else the browser. Never used for links from page content. */
export function DocumentAnchor({
  pageId,
  onOpen,
  ...props
}: Omit<ComponentPropsWithRef<'a'>, 'onClick'> & { pageId: string; onOpen?(id: string): void }) {
  const open = useContext(DocumentTabsContext)?.open ?? onOpen;
  const click = useTabClick()(pageId, (event) => {
    // A menu activates its item with a scripted click on Enter, so this one need not be trusted.
    if (!open || event.defaultPrevented || event.button) return;
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    open(pageId);
  });
  return <a {...props} onClick={click} />;
}
