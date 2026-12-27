import { useTabLink } from './document-tabs.js';
import { Link } from '@tanstack/react-router';
import { useEffect, useRef, useSyncExternalStore, type MouseEvent, type RefObject } from 'react';
import { PageListPins } from '@tmt/browser-ui/data-table';
import { UiTheme } from '@tmt/browser-ui/ui';
import { pageStage } from './list-stage.js';
import { inProjects } from './project-scope.js';
import { text } from './strings.js';
import { pageTitle } from './page-index.js';
import { visibleElement } from './visible-element.js';
import { getTheme, subscribeTheme } from './theme.js';
import type { PageSummary, PageTransport, TitleReadBudget } from './transport.js';

export const HOME_TITLE_PAGES = 24;
export const HOME_TITLE_BYTES = 16 * 1024 * 1024;

/** One Home generation's missing-title reads. Cached rows never enter this queue. */
export class HomeTitleHints {
  #lifetime = new AbortController();
  #budget: TitleReadBudget = { remainingBytes: HOME_TITLE_BYTES };
  #attempted = new Set<string>();
  #pending = new Map<string, () => boolean>();
  #running: Promise<void> | undefined;
  #retired = false;
  constructor(
    private readonly read: NonNullable<PageTransport['readTitle']>,
    private readonly publish: (id: string, title: string) => void,
    /** The pages whose title was read or is being read, kept from one list to the next (#9407). */
    private readonly known = new Set<string>(),
  ) {}
  enqueue(id: string, visible: () => boolean) {
    if (
      this.#lifetime.signal.aborted ||
      this.#retired ||
      this.known.has(id) ||
      this.#attempted.has(id) ||
      this.#attempted.size >= HOME_TITLE_PAGES ||
      this.#pending.size >= HOME_TITLE_PAGES
    )
      return;
    this.#pending.set(id, visible);
    this.#start();
  }
  #start() {
    if (this.#running) return;
    this.#running = this.#drain().finally(() => {
      this.#running = undefined;
      if (this.#pending.size) this.#start();
    });
  }
  async #drain() {
    while (
      this.#pending.size &&
      !this.#lifetime.signal.aborted &&
      this.#attempted.size < HOME_TITLE_PAGES &&
      this.#budget.remainingBytes > 0
    ) {
      const [id, visible] = this.#pending.entries().next().value!;
      this.#pending.delete(id);
      // Observer delivery can trail scrolling: admit the actual row, not its old callback.
      if (!visible()) continue;
      this.#attempted.add(id);
      this.known.add(id);
      let title: string | undefined;
      try {
        title = await this.read(id, this.#budget, this.#lifetime.signal);
      } catch {
        // A title is optional. Failed reads consume their page/byte budget and keep the label.
      }
      // The next list may ask again for a page that gave no title.
      if (title === undefined) this.known.delete(id);
      else if (!this.#lifetime.signal.aborted) this.publish(id, title);
    }
    this.#pending.clear();
  }
  /** A newer list took over: the read that runs still counts, and no other starts. */
  retire(): Promise<void> {
    this.#retired = true;
    this.#pending.clear();
    return this.#running ?? Promise.resolve();
  }
  close(): Promise<void> {
    this.#lifetime.abort();
    this.#pending.clear();
    return this.#running ?? Promise.resolve();
  }
}

/** Asks `hints` for the page's title once its element is on screen, when the list has none yet. */
export function useTitleHint(
  page: Pick<PageSummary, 'id' | 'titleMissing'>,
  hints: HomeTitleHints | undefined,
  element: RefObject<HTMLElement | null>,
) {
  useEffect(() => {
    if (!page.titleMissing || !hints) return;
    let intersecting = false;
    const observer = new IntersectionObserver((entries) => {
      intersecting = entries.some((entry) => entry.isIntersecting);
      if (intersecting)
        hints.enqueue(page.id, () => intersecting && visibleElement(element.current));
    });
    observer.observe(element.current!);
    return () => {
      intersecting = false;
      observer.disconnect();
    };
  }, [page.id, page.titleMissing, hints, element]);
}

/** The existing page link also supplies the visibility fence for optional title reads. */
export function HomeTitleLink({
  page,
  hints,
  onClick,
}: {
  page: PageSummary;
  hints?: HomeTitleHints;
  onClick?: (event: MouseEvent<HTMLAnchorElement>) => void;
}) {
  const link = useRef<HTMLAnchorElement>(null);
  useTitleHint(page, hints, link);
  const tabLink = useTabLink();
  const title = pageTitle(page);
  return (
    <Link
      ref={link}
      to="/pages/$pageId"
      params={{ pageId: page.id }}
      title={title}
      {...tabLink(page.id, onClick)}
    >
      {title}
    </Link>
  );
}

/** Pins use the admitted catalog in both Work views, even when the selected view has no rows. */
export function HomePinnedPages({
  pages,
  projects,
  hints,
}: {
  pages: readonly PageSummary[];
  projects: readonly string[];
  hints?: HomeTitleHints;
}) {
  const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);
  const pinned = inProjects(
    pages.filter((page) => page.pinned && !page.archived),
    projects,
  );
  if (!pinned.length) return null;
  const labels = text.pageList;
  return (
    <div className="work-catalog-pins">
      <UiTheme theme={theme}>
        <PageListPins
          label={labels.pinnedPages}
          pages={pinned.map((page) => {
            const stage = pageStage(page);
            return {
              id: page.id,
              title: <HomeTitleLink page={page} hints={hints} />,
              projects: page.projects ?? [],
              stage: stage ? labels.stageNames[stage] : undefined,
            };
          })}
        />
      </UiTheme>
    </div>
  );
}
