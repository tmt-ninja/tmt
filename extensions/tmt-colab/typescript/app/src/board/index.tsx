// All that a page mounts for its boards (#9466). The board itself comes with the first one that opens.
import { lazy, Suspense, useEffect, useRef } from 'react';
import { keepOpen, onPage, type Show, tellMissed, useMissed, useOpenBoard } from './boards.js';
import { DrawOn } from './draw-on.js';
import type { ThreadView } from '../thread-records.js';

const BoardDock = lazy(async () => {
  // A build gives the component its fonts (`board-assets.ts`). The dev server does not, and without
  // a place of its own the component asks a public host. It reads the place while it loads.
  if (import.meta.hot)
    Object.assign(window, {
      EXCALIDRAW_ASSET_PATH: '/node_modules/@excalidraw/excalidraw/dist/prod/',
    });
  return { default: (await import('./dock.js')).BoardDock };
});

const Opening = () => (
  <p role="status" className="board-opening">
    Opening the board…
  </p>
);

/** The page of a kept whiteboard, in the place where another page has its blocks. */
export function BoardPage({ page, archived }: { page: string; archived: boolean | undefined }) {
  const open = useOpenBoard();
  useEffect(() => keepOpen(page), [page]);
  return (
    <div className="board-page" data-shell-content-column="">
      {open?.kept && (
        <Suspense fallback={<Opening />}>
          <BoardDock shut={archived ? 'COLAB_PAGE_ARCHIVED' : undefined} />
        </Suspense>
      )}
    </div>
  );
}

export function Boards({
  page,
  show,
  hide,
  archived,
  threads,
}: {
  page: string;
  show: Show;
  hide: () => void;
  archived: boolean | undefined;
  threads: readonly ThreadView[] | undefined;
}) {
  const open = useOpenBoard();
  const missed = useMissed();
  const latest = useRef({ show, hide });
  latest.current = { show, hide };
  // Another page has other conversations, so its board does not stay open over this one.
  useEffect(
    () =>
      onPage(
        page,
        (thread) => latest.current.show(thread),
        () => latest.current.hide(),
      ),
    [page],
  );
  const thread = threads?.find(
    ({ ref }) => open?.conversation.key === `thread:${ref.writer}:${ref.id}`,
  );
  // As the serve says it when it refuses a change. It also decides while this page does not know yet.
  const shut = archived
    ? 'COLAB_PAGE_ARCHIVED'
    : thread?.deleted
      ? 'COLAB_THREAD_GONE'
      : thread?.resolved
        ? 'COLAB_THREAD_RESOLVED'
        : undefined;
  return (
    <>
      <DrawOn />
      {missed && (
        <p role="alert" className="board-opening board-missed">
          On the board that you closed: {missed}
          <button type="button" onClick={() => tellMissed(undefined)}>
            OK
          </button>
        </p>
      )}
      {open && !open.kept && (
        <Suspense fallback={<Opening />}>
          <BoardDock shut={shut} />
        </Suspense>
      )}
    </>
  );
}
