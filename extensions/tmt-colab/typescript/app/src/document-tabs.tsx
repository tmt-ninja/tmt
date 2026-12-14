import {
  createContext,
  useContext,
  useMemo,
  type ComponentPropsWithRef,
  type MouseEvent,
} from 'react';
import { Link, useRouter } from '@tanstack/react-router';
import { BrowserDocumentTabs, type BrowserDocumentTab } from '@tmt/browser-ui/document-tabs';
import '@tmt/browser-ui/document-tabs.css';
import { documentIds, tabValue } from './document-search.js';
import { validReadingId } from './reading-link.js';
import { text } from './strings.js';
import type { PageSummary } from './transport.js';

export function useDocumentTabs(
  current: string | undefined,
  search: Record<string, unknown>,
  pages: readonly PageSummary[],
) {
  const router = useRouter();
  return useMemo(() => {
    const ids = documentIds(search, current);
    const visible = ids.length > (current ? 1 : 0);
    // No inactive route matches: only the selected route's loader opens a page.
    function stay(next: string[]) {
      void router.navigate({
        search: (previous) => ({ ...previous, tabs: tabValue(next, current) }),
        hash: true,
        state: true,
        resetScroll: false,
      });
    }
    function select(pageId: string, next = ids) {
      if (pageId === current) return;
      const tabs = tabValue(next, pageId);
      void router.navigate({
        to: '/pages/$pageId',
        params: { pageId },
        search: tabs ? { tabs } : {},
      });
    }
    function openInTab(id: string) {
      if (ids.includes(id)) return;
      const next = [...ids, id];
      if (next.every(validReadingId) && next.join(',').length <= 4096) stay(next);
    }
    function close(id: string) {
      const index = ids.indexOf(id);
      const next = ids.filter((key) => key !== id);
      if (current === id && next.length) select(next[index] ?? next[index - 1], next);
      else stay(next);
    }
    function replace(id: string) {
      if (!visible) return undefined;
      const next = ids.includes(id)
        ? ids
        : current
          ? ids.map((key) => (key === current ? id : key))
          : [...ids, id];
      return tabValue(next, id);
    }
    const tabs = ids.map((id): BrowserDocumentTab => {
      const page = pages.find((item) => item.id === id);
      const fields = page?.summary?.fields;
      return {
        id,
        title: page?.title || text.unknownPageTitle,
        kind: fields?.team ? 'team' : fields?.owner ? 'agent' : 'page',
        attention: (page?.summary?.needsYou ?? 0) > 0,
      };
    });
    return {
      current,
      tabs,
      visible,
      openInTab,
      select,
      close,
      replace,
      closeOthers: () => stay([]),
    };
  }, [current, search, pages, router]);
}
export const DocumentTabsContext = createContext<ReturnType<typeof useDocumentTabs> | null>(null);

export function DocumentStrip({
  title,
  attention,
  syncing,
}: {
  title: string;
  attention?: boolean;
  syncing?: boolean;
}) {
  const model = useContext(DocumentTabsContext);
  if (!model?.visible) return null;
  return (
    <BrowserDocumentTabs
      label={text.teamWork.menu.openPages}
      current={model.current}
      tabs={model.tabs.map((tab) =>
        tab.id === model.current
          ? { ...tab, title, attention: attention ?? tab.attention, syncing }
          : tab,
      )}
      onSelect={model.select}
      onClose={model.close}
      onCloseOthers={model.closeOthers}
    />
  );
}

// Opt in at host-owned links only. Never infer navigation from renderer markup.
type AnchorProps = ComponentPropsWithRef<'a'> & { pageId: string };
function useDocumentClick(pageId: string, onClick: AnchorProps['onClick']) {
  const tabs = useContext(DocumentTabsContext);
  return (event: MouseEvent<HTMLAnchorElement>) => {
    if (
      tabs &&
      event.isTrusted &&
      !event.defaultPrevented &&
      !event.button &&
      !event.altKey &&
      !event.shiftKey &&
      (event.metaKey || event.ctrlKey) &&
      validReadingId(pageId)
    ) {
      event.preventDefault();
      tabs.openInTab(pageId);
      return;
    }
    onClick?.(event);
  };
}
export function DocumentAnchor({ pageId, onClick, ...props }: AnchorProps) {
  return <a {...props} onClick={useDocumentClick(pageId, onClick)} />;
}
export function DocumentLink({
  pageId,
  onClick,
  search,
  ...props
}: AnchorProps & { search?: { anchor?: string; read?: string } }) {
  const tabs = useContext(DocumentTabsContext)?.replace(pageId);
  return (
    <Link
      {...props}
      to="/pages/$pageId"
      params={{ pageId }}
      search={tabs ? { ...search, tabs } : search}
      onClick={useDocumentClick(pageId, onClick)}
    />
  );
}
