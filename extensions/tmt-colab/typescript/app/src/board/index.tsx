// All that a page mounts for its boards (#9466). An ordinary page does not wait for it: the rest comes
// in a file of its own once the page stands.
import { lazy, Suspense, useEffect, useRef } from 'react';
import { onPage } from './boards.js';

const Open = lazy(async () => ({ default: (await import('./open.js')).OpenBoards }));

export function Boards({ page, chat }: { page: string; chat(): void }) {
  const show = useRef(chat);
  show.current = chat;
  // Another page has other conversations, so its board does not stay open over this one.
  useEffect(() => onPage(() => show.current()), [page]);
  return (
    <Suspense>
      <Open />
    </Suspense>
  );
}
