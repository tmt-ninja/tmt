// All that a page mounts for its boards (#9466). The board itself comes with the first one that opens.
import { Component, lazy, type ReactNode, Suspense, useEffect, useRef } from 'react';
import { text } from '../strings.js';
import {
  chatOf,
  closeBoard,
  keepOpen,
  onPage,
  setChat,
  type Show,
  tellMissed,
  useMissed,
  useOpenBoard,
} from './boards.js';
import { DrawOn } from './draw-on.js';
import { onAsked } from './line.js';
import { isChatThread, type ThreadView } from '../thread-records.js';

const dock = () => {
  // A build gives the component its fonts (`board-assets.ts`). The dev server does not, and without
  // a place of its own the component asks a public host. It reads the place while it loads.
  if (import.meta.hot)
    Object.assign(window, {
      EXCALIDRAW_ASSET_PATH: '/node_modules/@excalidraw/excalidraw/dist/prod/',
    });
  return import('./dock.js');
};
const BoardDock = lazy(async () => ({ default: (await dock()).BoardDock }));
/** For an agent, also while the board is closed (#9466). When the code does not come, the serve asks
 * another tab. */
const drawFor = (ask: string) =>
  void dock().then(
    ({ drawForAgent }) => drawForAgent(ask),
    () => undefined,
  );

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
  topic,
  device,
  show,
  hide,
  archived,
  threads,
}: {
  page: string;
  /** The page is one topic of it, opened on its own (#9479). */
  topic: string | undefined;
  /** This browser's device: another one's Chat about the topic is not the Chat it writes in. */
  device: string | undefined;
  show: Show;
  hide: () => void;
  archived: boolean | undefined;
  threads: readonly ThreadView[] | undefined;
}) {
  const open = useOpenBoard();
  const missed = useMissed();
  const latest = useRef({ show, hide });
  latest.current = { show, hide };
  useEffect(() => onAsked(drawFor), []);
  const threadsNow = useRef(threads);
  threadsNow.current = threads;
  // Another page has other conversations, so its board does not stay open over this one.
  useEffect(
    () =>
      onPage(
        page,
        (ref) =>
          latest.current.show(
            threadsNow.current?.some((one) => isChatThread(one) && one.ref.id === ref?.id)
              ? undefined
              : ref,
          ),
        () => latest.current.hide(),
      ),
    [page, topic],
  );
  const own = threads?.find((one) => isChatThread(one) && one.ref.writer === device)?.ref;
  const chat = topic ? own && `thread:${own.writer}:${own.id}` : chatOf(page).key;
  useEffect(() => {
    setChat(chat);
    return () => setChat(undefined);
  }, [chat]);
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
      {/* Until this device's Chat about a topic has a message, there is no board to draw on. */}
      {chat && <DrawOn />}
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
