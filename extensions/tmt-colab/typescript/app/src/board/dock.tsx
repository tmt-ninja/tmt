// The board beside its conversation (#9466). It lies over the page, never over the conversation.
import './dock.css';
import { Maximize2, Minimize2, Plus, Presentation, X } from 'lucide-react';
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
  type FromAgent,
} from './boards.js';
import type { BoardHandle, KeptBoard } from './canvas.js';
import type { Area, BoardItem } from './structure.js';

const Canvas = lazy(async () => {
  // A build gives the component its fonts (`board-assets.ts`). The dev server does not, and without
  // a place of its own the component asks a public host, so the place stands before the import.
  if (import.meta.hot)
    Object.assign(window, {
      EXCALIDRAW_ASSET_PATH: '/node_modules/@excalidraw/excalidraw/dist/prod/',
    });
  return { default: (await import('./canvas.js')).BoardCanvas };
});
const phone = () => matchMedia('(max-width: 760px)').matches;

/** What an agent adds is blue unless it says otherwise, so that a person sees whose it is. */
const inBlue = (item: BoardItem): BoardItem =>
  item.color || item.kind === 'note' || item.kind === 'picture' ? item : { ...item, color: 'blue' };

export function BoardDock() {
  const open = useOpenBoard();
  const dark = useSyncExternalStore(subscribeTheme, getTheme) === 'dark';
  const [hand, setHand] = useState(false);
  const [wide, setWide] = useState(false);
  const [loaded, setLoaded] = useState<{ key: string; board: KeptBoard | undefined }>();
  const [ready, setReady] = useState<BoardHandle>();
  const [notice, setNotice] = useState<string>();
  const [agent, setAgent] = useState<{ by: string; count: number; takeBack(): void }>();
  const [asking, setAsking] = useState(false);
  const [areas, setAreas] = useState<(Area & { readonly picture: string })[]>();
  const [count, setCount] = useState(0);
  const key = open?.conversation.key;
  const region = useRef<HTMLElement>(null);
  const held = useRef(false);
  /** Whether the board, and not the conversation or the page, has the keys. */
  const [keys, setKeys] = useState(false);
  useEffect(() => {
    setReady(undefined);
    setAgent(undefined);
    setAreas(undefined);
    setAsking(false);
    setNotice(undefined);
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
  const show = (board: BoardHandle, drawn: FromAgent) => {
    const by = drawn.by ?? 'An agent';
    const added = 'board' in drawn ? drawn.board.items : (drawn.edit.put ?? []);
    const takeBack =
      'board' in drawn
        ? board.replace({ ...drawn.board, items: drawn.board.items.map(inBlue) })
        : board.edit({ ...drawn.edit, put: drawn.edit.put?.map(inBlue) });
    setAgent({
      by,
      count: added.length + ('edit' in drawn ? (drawn.edit.change ?? []).length : 0),
      takeBack,
    });
  };
  // Each request to open, also of a board that is open already, may bring a picture or a place.
  useEffect(() => {
    if (!open || !ready) return;
    if (open.conversation.passage && !loaded?.board)
      ready.start({ id: PASSAGE, kind: 'words', text: open.conversation.passage });
    for (const drawn of takeFromAgent(open.conversation.key)) {
      try {
        show(ready, drawn);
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
      const end = box?.width ? innerWidth - box.left + 12 : 12;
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
  const hands = conversation.key.startsWith('chat:') ? 'Give to agent' : 'Add to comment';
  const handOver = async (only: boolean) => {
    setAsking(false);
    const board = await ready!.give(only);
    if (!board.structure.items.length) return setNotice('Draw something first.');
    if (!(await give(conversation, board)))
      return setNotice('Open the conversation first, then give the board.');
    setNotice(undefined);
    if (phone()) putAside(true);
  };
  return (
    <>
      <div className="board-switch" role="group" aria-label="Chat or board">
        <button type="button" aria-pressed={aside} onClick={() => putAside(true)}>
          {conversation.label}
        </button>
        <button type="button" aria-pressed={!aside} onClick={() => putAside(false)}>
          Board
        </button>
        <button type="button" aria-label="Close the board" onClick={closeBoard}>
          <X aria-hidden="true" />
        </button>
      </div>
      <section
        ref={region}
        className="board-dock"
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
          if (event.key === 'Escape') held.current = asking || !!areas || !!ready?.busy();
        }}
        // A key on the board is not one for the page.
        onKeyDown={(event) => {
          event.stopPropagation();
          if (event.key !== 'Escape' || event.nativeEvent.isComposing) return;
          if (asking) setAsking(false);
          else if (areas) setAreas(undefined);
          else if (!held.current) closeBoard();
        }}
      >
        <header className="board-head">
          <Presentation aria-hidden="true" />
          <h2>Board</h2>
          <button
            type="button"
            className="board-of"
            aria-expanded={!!areas}
            disabled={!ready}
            onClick={async () => setAreas(areas ? undefined : await ready?.areas())}
          >
            {conversation.label === 'Chat' ? 'This Chat’s board' : 'This comment’s board'}
            {count > 1 && ` · ${count} areas`}
          </button>
          <span className="board-space" />
          <button
            type="button"
            className="board-button board-new"
            disabled={!ready}
            aria-label="New area"
            onClick={() => {
              setAreas(undefined);
              ready?.area();
            }}
          >
            <Plus aria-hidden="true" /> <span>New area</span>
          </button>
          <button
            type="button"
            className="board-button"
            data-first
            disabled={!ready}
            aria-expanded={asking}
            onClick={() => (ready!.selected() ? setAsking(!asking) : void handOver(false))}
          >
            {hands}
          </button>
          <button
            type="button"
            className="board-icon board-wider"
            aria-label={wide ? 'Show the page beside it' : 'Fill the page'}
            title={wide ? 'Show the page beside it' : 'Fill the page'}
            onClick={() => setWide(!wide)}
          >
            {wide ? <Minimize2 aria-hidden="true" /> : <Maximize2 aria-hidden="true" />}
          </button>
          <button
            type="button"
            className="board-icon board-close"
            aria-label="Close the whiteboard"
            title="Close"
            onClick={closeBoard}
          >
            <X aria-hidden="true" />
          </button>
        </header>
        <div className="board-body">
          <Suspense
            fallback={
              <p role="status" className="board-opening">
                Opening the board…
              </p>
            }
          >
            {loaded?.key === key && (
              <Canvas
                key={key}
                kept={loaded!.board}
                dark={dark}
                hand={hand}
                onHand={() => setHand(!hand)}
                onKeep={(board) => {
                  keepBoard(key!, board);
                }}
                onAreas={setCount}
                onReady={setReady}
              />
            )}
          </Suspense>
          {areas && (
            <div className="board-areas" role="group" aria-label="Areas">
              {areas.map((area, at) => (
                <button
                  key={at}
                  type="button"
                  onClick={() => {
                    setAreas(undefined);
                    ready?.show(area.at);
                  }}
                >
                  <img src={area.picture} alt="" />
                  <b>{area.name}</b>
                </button>
              ))}
              <button
                type="button"
                className="board-area-new"
                onClick={() => {
                  setAreas(undefined);
                  ready?.area();
                }}
              >
                <Plus aria-hidden="true" /> New area
              </button>
              <div className="board-keep board-float">
                <b>Keep as a page</b>
                <p>With its own work number, to refer to from other pages.</p>
                <input aria-label="Name of the page" placeholder="Name" />
                <button type="button" className="board-button" data-first disabled>
                  Keep · comes next
                </button>
              </div>
            </div>
          )}
          {asking && (
            <div className="board-pill board-float" role="group" aria-label="What to give">
              <b>Give</b>
              <button
                type="button"
                className="board-button"
                data-first
                onClick={() => void handOver(false)}
              >
                Whole board
              </button>
              <button type="button" className="board-button" onClick={() => void handOver(true)}>
                Only what I selected
              </button>
            </div>
          )}
          {agent && !asking && (
            <div className="board-pill board-float" role="status">
              <span className="board-who" aria-hidden="true">
                {agent.by.slice(0, 1).toUpperCase()}
              </span>
              <span>
                {agent.by} added {agent.count} {agent.count === 1 ? 'thing' : 'things'}
              </span>
              <button
                type="button"
                className="board-button"
                aria-label={`Undo what ${agent.by} added`}
                onClick={() => {
                  agent.takeBack();
                  setAgent(undefined);
                }}
              >
                Undo
              </button>
              <button
                type="button"
                className="board-button"
                data-first
                onClick={() => setAgent(undefined)}
              >
                Keep
              </button>
            </div>
          )}
          {notice && (
            <p role="status" className="board-pill board-float">
              {notice}
              <button
                type="button"
                className="board-icon"
                aria-label="Dismiss"
                onClick={() => setNotice(undefined)}
              >
                <X aria-hidden="true" />
              </button>
            </p>
          )}
        </div>
      </section>
    </>
  );
}
