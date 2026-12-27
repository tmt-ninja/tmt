import { getRouteApi } from '@tanstack/react-router';
import { useEffect, useRef, useState } from 'react';
import { HomeTitleHints } from './home-titles.js';
import type { PageSummary, SpaceHome } from './transport.js';

const rootRoute = getRouteApi('__root__');

/** The space's pages as the home list shows them: a missing title is filled by a bounded read
 * of the page itself (`hints`, enqueued by each title link), never by author-supplied text. */
export function useHomeSpace(space: SpaceHome): {
  pages: readonly PageSummary[];
  hints: HomeTitleHints | undefined;
} {
  const { transport } = rootRoute.useRouteContext();
  const [filled, setFilled] = useState(() => ({ transport, titles: new Map<string, string>() }));
  const [hints, setHints] = useState<HomeTitleHints>();
  // What this Home read stays known when its list is read again (#9407). Each list has its own
  // queue and budget, so a page that gave no title is asked again.
  const known = useRef<Set<string>>(new Set());
  const queues = useRef<Set<HomeTitleHints>>(new Set());
  useEffect(() => {
    const open = queues.current;
    return () => {
      known.current = new Set();
      for (const queue of open) void queue.close();
      open.clear();
    };
  }, [transport]);
  useEffect(() => {
    const read = transport.readTitle;
    if (!read) {
      setHints(undefined);
      return;
    }
    const next = new HomeTitleHints(
      read,
      (id, title) =>
        setFilled((previous) => ({
          transport,
          titles: new Map(previous.transport === transport ? previous.titles : []).set(id, title),
        })),
      known.current,
    );
    const open = queues.current;
    open.add(next);
    setHints(next);
    return () => void next.retire().then(() => open.delete(next));
  }, [transport, space.pages]);
  const pages = space.pages.map((page) =>
    page.titleMissing && filled.transport === transport && filled.titles.has(page.id)
      ? { ...page, title: filled.titles.get(page.id)!, titleMissing: false }
      : page,
  );
  return { pages, hints };
}

/** The tab title both home views share. */
export function useSpaceTitle(title: string | undefined, product: string): void {
  useEffect(() => {
    if (title === undefined) return;
    document.title = title === product ? product : `${title} · ${product}`;
  }, [title, product]);
}
