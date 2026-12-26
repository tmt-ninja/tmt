// All that a page mounts for its boards (#9466). The board itself comes with the first one that opens.
import { lazy, Suspense, useEffect, useRef } from 'react';
import { onPage, type Show, useOpenBoard } from './boards.js';
import { DrawOn } from './draw-on.js';

const BoardDock = lazy(async () => {
  // A build gives the component its fonts (`board-assets.ts`). The dev server does not, and without
  // a place of its own the component asks a public host. It reads the place while it loads.
  if (import.meta.hot)
    Object.assign(window, {
      EXCALIDRAW_ASSET_PATH: '/node_modules/@excalidraw/excalidraw/dist/prod/',
    });
  return { default: (await import('./dock.js')).BoardDock };
});

export function Boards({ page, show }: { page: string; show: Show }) {
  const open = useOpenBoard();
  const latest = useRef(show);
  latest.current = show;
  // Another page has other conversations, so its board does not stay open over this one.
  useEffect(() => onPage(page, (thread) => latest.current(thread)), [page]);
  return (
    <>
      <DrawOn />
      {open && (
        <Suspense
          fallback={
            <p role="status" className="board-opening">
              Opening the board…
            </p>
          }
        >
          <BoardDock />
        </Suspense>
      )}
    </>
  );
}
