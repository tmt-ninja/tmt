// The board beside its conversation (#9466). It lies over the page, never over the conversation.
import './dock.css';
import { Maximize2, Minimize2, MessageSquare, X } from 'lucide-react';
import { lazy, Suspense, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { getTheme, subscribeTheme } from '../theme.js';
import {
  closeBoard,
  flush,
  give,
  keepBoard,
  loadBoard,
  putAside,
  takeWaiting,
  useOpenBoard,
} from './boards.js';
import type { BoardHandle, KeptBoard } from './canvas.js';

const Canvas = lazy(() =>
  import('./canvas.js').then(({ BoardCanvas }) => ({ default: BoardCanvas })),
);

export function BoardDock() {
  const open = useOpenBoard();
  const dark = useSyncExternalStore(subscribeTheme, getTheme) === 'dark';
  const [hand, setHand] = useState(false);
  const [wide, setWide] = useState(false);
  const [loaded, setLoaded] = useState<{ key: string; board: KeptBoard | undefined }>();
  const [ready, setReady] = useState<BoardHandle>();
  const [notice, setNotice] = useState<string>();
  const key = open?.conversation.key;
  const region = useRef<HTMLElement>(null);
  useEffect(() => {
    setReady(undefined);
    if (!key) return setLoaded(undefined);
    let current = true;
    void loadBoard(key).then(
      (board) => current && setLoaded({ key, board }),
      () => current && setLoaded({ key, board: undefined }),
    );
    return () => {
      current = false;
      flush();
    };
  }, [key]);
  // Each request to open, also of a board that is open already, may bring a picture or a place.
  useEffect(() => {
    if (!open || !ready) return;
    const { view, drawing } = takeWaiting();
    if (view) ready.look(view);
    if (drawing) void ready.picture(drawing.file, drawing.name, drawing.size);
  }, [open, ready]);
  useEffect(() => {
    Object.assign(window, { tmtBoard: ready });
  }, [ready]);
  if (!open) return null;
  const { conversation, aside } = open;
  return (
    <section
      ref={region}
      className="colab-board-dock"
      aria-label="Whiteboard"
      data-wide={wide || undefined}
      data-aside={aside || undefined}
      onKeyDown={(event) => event.stopPropagation()}
    >
      <header className="colab-board-head">
        <h2>Whiteboard</h2>
        <span className="colab-board-of">{conversation.label}</span>
        <span className="colab-board-space" />
        <button type="button" aria-pressed={hand} onClick={() => setHand(!hand)}>
          Hand-drawn
        </button>
        <button type="button" title="Its own name and work number: comes in the next step" disabled>
          Keep as a page
        </button>
        <button
          type="button"
          className="colab-board-give"
          disabled={!ready}
          onClick={async () => {
            const board = await ready!.give();
            if (!board.structure.items.length) return setNotice('Draw something first.');
            if (!give(conversation, board))
              return setNotice('Open the conversation first, then give the board.');
            setNotice(undefined);
            if (matchMedia('(max-width: 760px)').matches) putAside(true);
          }}
        >
          Give to agent
        </button>
        <button
          type="button"
          className="colab-board-wider"
          aria-label={wide ? 'Narrower' : 'Wider'}
          onClick={() => setWide(!wide)}
        >
          {wide ? <Minimize2 aria-hidden="true" /> : <Maximize2 aria-hidden="true" />}
        </button>
        <button type="button" className="colab-board-back" onClick={() => putAside(true)}>
          <MessageSquare aria-hidden="true" /> Chat
        </button>
        <button type="button" aria-label="Close the whiteboard" onClick={closeBoard}>
          <X aria-hidden="true" />
        </button>
      </header>
      {notice && (
        <p role="status" className="colab-board-notice">
          {notice}
        </p>
      )}
      <Suspense fallback={<p role="status">Opening the whiteboard…</p>}>
        {loaded?.key === key && (
          <Canvas
            key={key}
            kept={loaded!.board}
            dark={dark}
            hand={hand}
            onKeep={(board) => keepBoard(key!, board)}
            onReady={setReady}
          />
        )}
      </Suspense>
    </section>
  );
}
