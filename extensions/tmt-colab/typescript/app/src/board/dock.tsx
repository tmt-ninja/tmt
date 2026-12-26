// The board beside its conversation (#9466). It lies over the page, never over the conversation.
import './dock.css';
import { Maximize2, Minimize2, MessageSquare, X } from 'lucide-react';
import {
  lazy,
  Suspense,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';
import { getTheme, subscribeTheme } from '../theme.js';
import {
  closeBoard,
  flush,
  give,
  keepBoard,
  loadBoard,
  PASSAGE,
  putAside,
  takeFromAgent,
  takeWaiting,
  useOpenBoard,
} from './boards.js';
import type { BoardHandle, KeptBoard } from './canvas.js';

const Canvas = lazy(async () => {
  // The component's fonts come from this app; without this it asks a public host for them. It reads
  // the place while its module is evaluated, so it stands here before the import.
  Object.assign(window, { EXCALIDRAW_ASSET_PATH: new URL('/colab/board/', location.href).href });
  return { default: (await import('./canvas.js')).BoardCanvas };
});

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
  const held = useRef(false);
  /** Whether the board, and not the conversation or the page, has the keys. */
  const [keys, setKeys] = useState(false);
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
    if (open.conversation.passage && !loaded?.board)
      ready.start({ id: PASSAGE, kind: 'words', text: open.conversation.passage });
    for (const drawn of takeFromAgent(open.conversation.key)) {
      try {
        if ('board' in drawn) ready.replace(drawn.board);
        else ready.edit(drawn.edit);
        setNotice('An agent drew on this board. Undo takes it back.');
      } catch (error) {
        setNotice(`An agent's drawing could not be shown. ${(error as Error).message}`);
      }
    }
    const { view, drawing } = takeWaiting();
    if (view) ready.look(view);
    if (drawing) void ready.picture(drawing.file, drawing.name, drawing.size);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, ready]);
  useEffect(() => {
    Object.assign(window, { tmtBoard: ready });
  }, [ready]);
  // It stands at the edge of the conversation, wherever the page's layout puts that. Without an open
  // conversation it takes the window's end.
  useLayoutEffect(() => {
    if (!open) return;
    let frame = 0;
    const place = () => {
      frame = requestAnimationFrame(place);
      const chat = document.querySelector('.discussion-region')?.closest('.tmt-side-panel');
      const box = chat?.getBoundingClientRect();
      const end = box?.width ? innerWidth - box.left + 8 : 12;
      const next = `${Math.max(12, Math.round(end))}px`;
      const style = region.current?.style;
      if (style && style.getPropertyValue('--board-end') !== next)
        style.setProperty('--board-end', next);
    };
    place();
    return () => cancelAnimationFrame(frame);
  }, [open]);
  if (!open) return null;
  const { conversation, aside } = open;
  return (
    <section
      ref={region}
      className="colab-board-dock"
      aria-label="Whiteboard"
      data-key={key}
      data-wide={wide || undefined}
      data-aside={aside || undefined}
      data-keys={keys || undefined}
      onFocus={() => setKeys(true)}
      onBlur={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget)) setKeys(false);
      }}
      onKeyDownCapture={(event) => {
        // The component ends a selection on this very press, so what it had is read before it.
        if (event.key === 'Escape') held.current = !!ready?.busy();
      }}
      // A key on the board is not one for the page.
      onKeyDown={(event) => {
        event.stopPropagation();
        if (event.key === 'Escape' && !held.current && !event.nativeEvent.isComposing) closeBoard();
      }}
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
