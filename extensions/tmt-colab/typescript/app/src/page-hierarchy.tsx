import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  UiTheme,
} from '@tmt/browser-ui/ui';
import '@tmt/browser-ui/ui.css';
import { browserUiClasses as c } from '@tmt/browser-ui/static';
import { ArrowLeft, FileText, ListTree } from 'lucide-react';
import { useMemo, useSyncExternalStore, type ReactNode } from 'react';
import { DocumentAnchor } from './document-tabs.js';
import { text } from './strings.js';
import { getTheme, subscribeTheme } from './theme.js';
import { useMedia } from './use-media.js';
import type { RelatedPage } from './related-pages.js';
import type { PageSummary } from './transport.js';

import { subpageTree, type SubpageRow } from './work-tree.js';
import type { StoredWork } from './work.js';
import './page-hierarchy.css';

const t = text.pageHierarchy;

/** One page in a hierarchy menu: its title, opening it, and its own state. */
function PageItem({ row, href, current }: { row: SubpageRow; href: string; current?: boolean }) {
  const title = row.title ?? text.workBand.unknownPage;
  return (
    <DropdownMenuItem asChild>
      <DocumentAnchor
        pageId={row.id}
        href={href}
        className="page-hierarchy-item"
        aria-current={current ? 'page' : undefined}
      >
        <span className="page-hierarchy-title" title={title}>
          {current ? t.thisPage(title) : title}
        </span>
        <span className={`page-hierarchy-state ${c.countChip}`} data-state={row.state ?? 'unknown'}>
          {row.state ? text.workBand.taskState[row.state] : text.workBand.unknown}
        </span>
      </DocumentAnchor>
    </DropdownMenuItem>
  );
}

/**
 * The page's place in its hierarchy (#5506): the parent chip names the parent and opens a menu to
 * go back up or across to a sibling. The owner list also tells the page whether it has sub-pages.
 */
export function usePageHierarchy({
  pages,
  pageId,
  work,
  pageHref,
}: {
  pages?: readonly PageSummary[];
  pageId: string;
  work?: StoredWork;
  pageHref(pageId: string): string;
}): {
  parent?: ReactNode;
  children: readonly SubpageRow[];
  hasSubpages: boolean;
  subpageCount: number;
  parentPage?: { id: string; title: string };
} {
  const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);

  const tree = useMemo(() => subpageTree(pageId, work, pages), [pageId, work, pages]);
  const link = pages?.find((page) => page.id === pageId)?.summary?.parent;
  const holder = link && pages?.find((page) => page.id === link.page);
  let parent: ReactNode;
  if (link && holder) {
    const siblings = tree.childrenOf(link.page);
    parent = (
      <UiTheme theme={theme}>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              className={`page-hierarchy-parent ${c.countChip}`}
              aria-label={`${t.parentLabel} ${holder.title}`}
            >
              <ListTree className="page-hierarchy-icon" aria-hidden="true" />
              <span>{t.parentLabel}</span>
              <span className="page-hierarchy-name" title={holder.title}>
                {holder.title}
              </span>
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="page-hierarchy-menu">
            <DropdownMenuItem asChild>
              <DocumentAnchor
                pageId={link.page}
                href={pageHref(link.page)}
                className="page-hierarchy-item"
              >
                <ArrowLeft aria-hidden="true" />
                <span className="page-hierarchy-title">{t.back(holder.title)}</span>
              </DocumentAnchor>
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuLabel>{t.siblings(holder.title, siblings.length)}</DropdownMenuLabel>
            {siblings.map((row) => (
              <PageItem
                key={row.id}
                row={row}
                href={pageHref(row.id)}
                current={row.id === pageId}
              />
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      </UiTheme>
    );
  }
  return {
    parent,
    children: tree.top,
    hasSubpages: tree.top.length > 0,
    subpageCount: tree.top.length,
    parentPage: link && holder ? { id: link.page, title: holder.title } : undefined,
  };
}

/** Proposal A (#7570). The overflow repeats the whole ordered list, including visible chips. */
export function RelatedPages({
  rows,
  pageHref,
  openPage,
}: {
  rows: readonly RelatedPage[];
  pageHref(id: string): string;
  openPage(id: string): void;
}) {
  const limit = useMedia('(max-width: 640px)') ? 2 : 4;
  const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);
  if (!rows.length) return null;
  const labels = text.related;
  function link(row: RelatedPage, menu = false) {
    return (
      <DocumentAnchor
        key={row.id}
        pageId={row.id}
        href={pageHref(row.id)}
        className={menu ? 'page-hierarchy-item' : 'related-chip'}
        onOpen={openPage}
      >
        {menu && <FileText className="page-hierarchy-icon" aria-hidden="true" />}
        <span className="page-hierarchy-title" title={row.title}>
          {row.title}
        </span>
        <span className="related-kind">{labels.kind[row.kind]}</span>
      </DocumentAnchor>
    );
  }
  return (
    <section className="related-pages" aria-label={labels.heading}>
      <h2>
        {labels.heading}
        <span>{labels.count(rows.length)}</span>
      </h2>
      <div className="related-strip">
        {rows.slice(0, limit).map((row) => link(row))}
        {rows.length > limit && (
          <UiTheme theme={theme}>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <button className="related-more" type="button" aria-label={labels.all(rows.length)}>
                  +{rows.length - limit}
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="related-menu">
                <DropdownMenuLabel>{labels.all(rows.length)}</DropdownMenuLabel>
                {rows.map((row) => (
                  <DropdownMenuItem key={row.id} asChild>
                    {link(row, true)}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          </UiTheme>
        )}
      </div>
    </section>
  );
}
