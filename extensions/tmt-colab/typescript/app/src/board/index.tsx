// All that a page mounts for its boards (#9466). The board itself comes with the first one that opens.
import { Component, lazy, type ReactNode, Suspense, useEffect, useRef } from 'react';
import { text } from '../strings.js';
import {
  closeBoard,
  keepOpen,
  onPage,
  type Show,
  tellMissed,
  useMissed,
  useOpenBoard,
} from './boards.js';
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

/** A board that cannot be shown says so and leaves the page as it is: without this the page's own
 * boundary draws all of it again, and the board is gone without a word (#9547). Its code may not have
 * come, and Chromium does not ask for it again until the page reloads. */
class BoardBoundary extends Component<
  { kept?: boolean; children: ReactNode },
  { failed: boolean }
> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  render() {
    if (!this.state.failed) return this.props.children;
    return (
      <p role="alert" className="board-opening board-missed">
        The whiteboard could not be shown. Reload the page{!this.props.kept && ' and open it again'}
        .
        <button type="button" onClick={() => location.reload()}>
          {text.reload}
        </button>
        {!this.props.kept && (
          <button type="button" onClick={closeBoard}>
            Close
          </button>
        )}
      </p>
    );
  }
}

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
        <BoardBoundary kept>
          <Suspense fallback={<Opening />}>
            <BoardDock shut={archived ? 'COLAB_PAGE_ARCHIVED' : undefined} />
          </Suspense>
        </BoardBoundary>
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
        <BoardBoundary>
          <Suspense fallback={<Opening />}>
            <BoardDock shut={shut} />
          </Suspense>
        </BoardBoundary>
      )}
    </>
  );
}
