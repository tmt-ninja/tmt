import {
  createContext,
  useContext,
  useMemo,
  type ComponentPropsWithRef,
  type MouseEvent,
} from 'react';
import { useRouter } from '@tanstack/react-router';
import { BrowserDocumentTabs, type BrowserDocumentTab } from '@tmt/browser-ui/document-tabs';
import '@tmt/browser-ui/document-tabs.css';
import { documentIds, tabValue } from './document-search.js';
import { openSearch, pageSearch } from './reading-link.js';
import { text } from './strings.js';
import type { PageSummary } from './transport.js';

/** The pages open as tabs beside the one on screen (#7522). The address owns the set. Only the
 * selected route's loader opens a page, so an inactive tab is a title and holds no connection. */
export interface DocumentTabs {
  current: string;
  tabs: readonly BrowserDocumentTab[];
  /** Adds a page behind the current one. */
  openInTab(id: string): void;
  /** Shows a page: its own tab when it has one, else the current tab. */
  open(id: string): void;
  close(id: string): void;
  closeOthers(): void;
}

export function useDocumentTabs(
  current: string | undefined,
  search: Record<string, unknown>,
  pages: readonly PageSummary[],
): DocumentTabs | undefined {
  const router = useRouter();
  return useMemo(() => {
    if (!current) return undefined;
    const ids = documentIds(search, current);
    // Changing the set is not a visit: Back leaves the page rather than undoing it.
    const keep = (next: readonly string[]) =>
      void router.navigate({
        to: '/pages/$pageId',
        params: { pageId: current },
        search: { ...pageSearch(search), ...openSearch(search), tabs: tabValue(next, current) },
        hash: true,
        state: true,
        replace: true,
        resetScroll: false,
      });
    const show = (id: string, next: readonly string[]) =>
      void router.navigate({
        to: '/pages/$pageId',
        params: { pageId: id },
        search: { tabs: tabValue(next, id) },
      });
    return {
      current,
      tabs: ids.map((id) => {
        const page = pages.find((item) => item.id === id);
        const fields = page?.summary?.fields;
        return {
          id,
          title: page?.title || text.unknownPageTitle,
          kind: fields?.team ? 'team' : fields?.owner ? 'agent' : 'page',
          attention: (page?.summary?.needsYou ?? 0) > 0,
        };
      }),
      openInTab(id) {
        const next = [...ids, id];
        if (!ids.includes(id) && tabValue(next, current)) keep(next);
      },
      open(id) {
        if (id === current) return;
        show(id, ids.includes(id) ? ids : ids.map((held) => (held === current ? id : held)));
      },
      close(id) {
        const index = ids.indexOf(id);
        const next = ids.filter((held) => held !== id);
        if (id !== current) keep(next);
        else if (next.length) show(next[index] ?? next[index - 1], next);
      },
      closeOthers: () => keep([current]),
    };
  }, [current, search, pages, router]);
}
export const DocumentTabsContext = createContext<DocumentTabs | undefined>(undefined);

/** More than one page is open, so the strip shows and names the current page. */
export const useDocumentStrip = () => {
  const documents = useContext(DocumentTabsContext);
  return documents && documents.tabs.length > 1 ? documents : undefined;
};

export function DocumentStrip({ title }: { title: string }) {
  const documents = useDocumentStrip();
  if (!documents) return null;
  return (
    <div className="colab-document-tabs">
      <BrowserDocumentTabs
        label={text.teamWork.menu.openPages}
        current={documents.current}
        tabs={documents.tabs.map((tab) => (tab.id === documents.current ? { ...tab, title } : tab))}
        onSelect={documents.open}
        onClose={documents.close}
        onCloseOthers={documents.closeOthers}
      />
    </div>
  );
}

/** Cmd/Ctrl-click on a page link the host draws opens a tab; any other click is `otherwise`'s. */
export function useTabClick() {
  const documents = useContext(DocumentTabsContext);
  return (pageId: string, otherwise?: (event: MouseEvent<HTMLAnchorElement>) => void) =>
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
      documents.openInTab(pageId);
    };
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
