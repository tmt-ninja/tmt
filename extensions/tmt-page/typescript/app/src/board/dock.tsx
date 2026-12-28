// The board beside its conversation (#9466). It lies over the page, never over the conversation.
import './dock.css';
import { pagePath } from '@tmt/browser-ui/shell';
import { Maximize2, Minimize2, Plus, Presentation, X } from 'lucide-react';
import {
  useEffect,
  useLayoutEffect,
  useReducer,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';
import { DocumentAnchor } from '../document-tabs.js';
import { getTheme, subscribeTheme } from '../theme.js';
import {
  boardCopies,
  closeBoard,
  give,
  keepSettled,
  keepView,
  loadSettled,
  loadView,
  PASSAGE,
  phone,
  putAside,
  takeWaiting,
  tellMissed,
  useOpenBoard,
} from './boards.js';
import { BoardCanvas, pictureOf, type BoardHandle, type BoardView } from './canvas.js';
import { type BoardOp, type AppliedBoardChange, type Item, type Items } from './record.js';
import { addLate, closeSession, openSession, type Session } from './session.js';
import { withUnknown, type Area, type BoardItem } from './structure.js';
import type { BoardChannel, BoardWatcher } from './sync.js';

export { drawForAgent } from './agent-picture.js';

/** Why the board does not take a change, for the person who drew it. */
const WHY: Record<string, string> = {
  COLAB_THREAD_RESOLVED: 'This comment is resolved. Reopen it to draw on its board.',
  COLAB_PAGE_ARCHIVED: 'This page is archived, so its boards can only be seen.',
  COLAB_THREAD_GONE: 'This comment is not there any more.',
  COLAB_STATE_MISSING: 'The whiteboard of this page is not there.',
  COLAB_UNAVAILABLE: 'The board cannot be opened now. Close it and try again.',
};
/** The page says when this begins and ends, so the serve's word is only about that one change: the page
 * may not hear of a comment that was resolved and at once reopened. */
const PASSING = new Set(['COLAB_THREAD_RESOLVED', 'COLAB_PAGE_ARCHIVED']);
const withoutWhy = (now: string | undefined) =>
  now && Object.values(WHY).includes(now) ? undefined : now;
/** The person can draw on, but something is missing. */
const LOST = 'The connection was away for long. Some of your last changes are not on the board.';
/** How long an export waits for a picture that is on its way to the serve. */
const UPLOAD_MS = 10_000;
const reason = (code: string, message?: string) =>
  WHY[code] ?? (code === 'COLAB_STALE_BASE' ? LOST : (message ?? 'The board could not take that.'));
const afterwards = (code: string, message?: string) =>
  tellMissed(`What you drew last is not on it. ${reason(code, message)}`);
const notKept = (why: string) => tellMissed(`The whiteboard was not kept as a page. ${why}`);
/** Who drew, and in words what their Undo still has to take back. The board is the owner's, so what
 * no agent had drawn is "yours". */
function agentsDid(changes: readonly AppliedBoardChange[], undo: readonly BoardOp[]) {
  if (!undo.length) return undefined;
  const persons = new Set(changes.flatMap(({ others }) => others ?? []));
  const verbs = new Map<string, Set<string>>();
  const back = new Set(undo.flatMap((op) => ('restore' in op ? [op.id] : [])));
  for (const op of undo) {
    if (back.has(op.id) && !('restore' in op)) continue; // it also gets its old fields again
    const verb = 'delete' in op ? 'added' : 'restore' in op ? 'removed' : 'changed';
    const kind = verb !== 'added' && persons.has(op.id) ? `${verb} of yours` : verb;
    verbs.set(kind, (verbs.get(kind) ?? new Set()).add(op.id));
  }
  const did = ['added', 'changed', 'changed of yours', 'removed', 'removed of yours'].flatMap(
    (kind) => {
      const many = verbs.get(kind)?.size;
      const [verb, ...whose] = kind.split(' ');
      if (!many) return [];
      return [
        [verb!, many, ...(whose.length ? whose : [many === 1 ? 'thing' : 'things'])].join(' '),
      ];
    },
  );
  return {
    by: [...new Set(changes.map((change) => change.agent!))].join(' and '),
    did: did.join(', '),
    verb: did.length > 1 ? 'did' : did[0]!.split(' ')[0],
  };
}
interface Loaded {
  readonly key: string;
  readonly session: Session;
  readonly items: readonly BoardItem[];
  readonly view: BoardView | undefined;
}

/** The page that keeps a board, from the conversation that it came from. */
function KeptPage({ channel: { kept }, children }: { channel: BoardChannel; children: string }) {
  return (
    <DocumentAnchor className="board-button" pageId={kept!.page} href={pagePath(kept!.page)}>
      {children}
    </DocumentAnchor>
  );
}
function KeepCard({ channel }: { channel: BoardChannel }) {
  const { keeping } = channel;
  const [name, setName] = useState(keeping?.title ?? '');
  const busy = !!keeping && !keeping.failed;
  if (channel.kept)
    return (
      <div className="board-keep board-float">
        <b>Kept as {channel.kept.workNumber ?? 'a page'}</b>
        <p>It is one whiteboard, here and on its page.</p>
        <KeptPage channel={channel}>Open the page</KeptPage>
      </div>
    );
  return (
    <form
      className="board-keep board-float"
      onSubmit={(event) => {
        event.preventDefault();
        if (name.trim()) channel.keep(name);
      }}
    >
      <b>Keep as a page</b>
      <p>With its own work number, to refer to from other pages.</p>
      <input
        aria-label="Name of the page"
        placeholder="Name"
        value={name}
        readOnly={busy}
        onChange={({ target }) => setName(target.value)}
      />
      {keeping?.failed && <p role="alert">{keeping.failed}</p>}
      <button type="submit" className="board-button" data-first disabled={busy || !name.trim()}>
        {busy ? 'Keeping…' : 'Keep'}
      </button>
    </form>
  );
}

/** `shut`: why the page takes no drawing now, as one of `WHY`. */
export function BoardDock({ shut }: { shut: string | undefined }) {
  const open = useOpenBoard();
  const dark = useSyncExternalStore(subscribeTheme, getTheme) === 'dark';
  const [hand, setHand] = useState(false);
  const [wide, setWide] = useState(false);
  const [loaded, setLoaded] = useState<Loaded>();
  /** The connection is away: the board is not here yet, or what was drawn is not stored yet. */
  const [slow, setSlow] = useState(false);
  /** Why the serve did not open the board. */
  const [refused, setRefused] = useState<string>();
  const closed = !!(shut ?? refused);
  const handle = useRef<BoardHandle>(undefined);
  /** The board as this tab and the serve agreed on it last. */
  const shown = useRef<Items>(new Map());
  const [ready, setReady] = useState<BoardHandle>();
  const [notice, setNotice] = useState<string>();
  const [settled, setSettled] = useState(0);
  /** An Undo that the serve has not answered. If it is refused, the agent's drawing is there again,
   * and so is its Undo. */
  const undoing = useRef<number>(undefined);
  /** The channel keeps the board, and this draws the bar for what agents did again. */
  const [, again] = useReducer((times: number) => times + 1, 0);
  const settle = (key: string, revision: number) => {
    keepSettled(key, revision);
    setSettled(revision);
  };
  const [asking, setAsking] = useState(false);
  const [areas, setAreas] = useState<(Area & { readonly picture: string })[]>();
  const [count, setCount] = useState(0);
  const key = open?.conversation.key;
  const region = useRef<HTMLElement>(null);
  const stood = useRef<readonly [number, number]>(undefined);
  /** Whether the board, and not the conversation or the page, has the keys. */
  const [keys, setKeys] = useState(false);
  useEffect(() => {
    setReady(undefined);
    setAreas(undefined);
    setAsking(false);
    setNotice(undefined);
    setLoaded(undefined);
    setRefused(undefined);
    setSlow(false);
    undoing.current = undefined;
    if (!key) return;
    let current = true;
    let session: Session | undefined;
    let arrived = false;
    let early: string | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const wait = (waits: boolean) => {
      clearTimeout(timer);
      if (waits) timer = setTimeout(() => current && setSlow(true), 2000);
      else if (current) {
        setSlow(false);
        if (undoing.current) settle(key, undoing.current);
        undoing.current = undefined;
      }
    };
    const watcher: BoardWatcher = {
      moved: (items) => {
        // What comes before the drawing is there is drawn once it is.
        if (!handle.current) return;
        const before = shown.current;
        shown.current = items;
        if (session?.channel.drawn.length) again();
        handle.current.follow(before as never, items as never);
      },
      refused: (code, message) => {
        if (!current) return;
        undoing.current = undefined;
        // It is not here, and no connection brings it: nobody waits.
        if (!arrived) {
          wait(false);
          early = reason(code, message);
        }
        setNotice(reason(code, message));
        if (code in WHY && !PASSING.has(code)) setRefused(code);
      },
      waiting: wait,
      drawn: () => current && again(),
      kept: () => current && again(),
    };
    void (async () => {
      wait(true);
      const mine = await openSession(key, watcher, () => current);
      if (!mine) return;
      if (!current) return closeSession(mine, afterwards, notKept);
      session = mine;
      const { channel } = mine;
      const [view] = await Promise.all([loadView(key), channel.ready()]);
      if (!current) return;
      arrived = true;
      if (early) {
        // It was refused, and has come after all.
        setRefused(undefined);
        setNotice((now) => (now === early ? undefined : now));
      }
      wait(channel.waits);
      shown.current = channel.items;
      setLoaded({
        key,
        session: mine,
        items: [...channel.items.values()] as unknown as BoardItem[],
        view,
      });
    })();
    return () => {
      current = false;
      clearTimeout(timer);
      // The stroke or the words that nobody finished belong to the board, too.
      handle.current?.flush();
      handle.current = undefined;
      if (session) closeSession(session, afterwards, notKept);
    };
  }, [key]);
  useEffect(() => {
    if (!open?.kept || !ready || !loaded) return;
    const { channel, page } = loaded.session;
    return boardCopies(page, async () => {
      // A picture that is on its way is on the screen and not on the board yet.
      const { pictures: coming } = loaded.session;
      await Promise.race([Promise.all(coming), new Promise((done) => setTimeout(done, UPLOAD_MS))]);
      if (coming.size) throw new Error('A picture is still on its way to the whiteboard.');
      // All of the copy is of these, whatever the screen shows of them by now.
      const { items } = channel;
      const files = [
        ...new Set(
          [...items.values()].flatMap(({ file }) => (typeof file === 'string' ? [file] : [])),
        ),
      ];
      const blobs = new Map(
        await Promise.all(files.map(async (id) => [id, await channel.file(id)] as const)),
      );
      const look = await pictureOf([...items.values()] as unknown as BoardItem[], blobs, dark);
      const bytes = async (blob: Blob) => new Uint8Array(await blob.arrayBuffer());
      return {
        items: Object.fromEntries(items),
        look: await bytes(look),
        pictures: await Promise.all(
          [...blobs].map(async ([id, blob]) => ({ id, kind: blob.type, bytes: await bytes(blob) })),
        ),
      };
    });
  }, [open, ready, loaded, dark]);
  // Once the page knows it, the page also says when it is over: the comment was reopened.
  useEffect(() => {
    if (shut) setNotice(WHY[shut]);
    else setNotice(withoutWhy);
    setRefused(undefined);
  }, [shut, key]);
  const channel = loaded?.session.channel;
  // What nobody has said Undo or Keep to, and what of it can still be taken back.
  const drawn = channel?.drawn.filter(({ revision }) => revision > settled) ?? [];
  const agent = ready && channel && agentsDid(drawn, channel.undoOf(drawn));
  const newest = drawn.at(-1)?.revision;
  useEffect(() => {
    if (ready && channel && newest)
      ready.reveal(drawn.flatMap(({ ops }) => ops.map(({ id }) => id)));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ready, channel, newest]);
  useEffect(() => {
    if (!key) return;
    const hear = () => setSettled(loadSettled(key));
    hear();
    addEventListener('storage', hear);
    return () => removeEventListener('storage', hear);
  }, [key]);
  // Each request to open, also of a board that is open already, may bring a picture or a place.
  useEffect(() => {
    if (!open || !ready) return;
    if (open.conversation.passage && !loaded?.items.length)
      ready.start({ id: PASSAGE, kind: 'words', text: open.conversation.passage });
    const { view, drawing, focus } = takeWaiting();
    if (view) ready.look(view);
    if (drawing) void ready.picture(drawing.file, drawing.name, drawing.size);
    // A panel that closes gives the focus back to its own button first.
    if (focus) requestAnimationFrame(() => ready.focus());
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, ready]);
  useEffect(() => {
    handle.current = ready;
    const now = loaded?.session.channel.items;
    if (ready && now && now !== shown.current) {
      ready.follow(shown.current as never, now as never);
      shown.current = now;
    }
    Object.assign(window, { tmtBoard: ready });
    // eslint-disable-next-line react-hooks/exhaustive-deps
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
      // The component measures its own place only when its size changes. The board also slides in and
      // moves along with Chat, and a stroke would land where the pointer is not.
      const { left = 0, top = 0 } = region.current?.getBoundingClientRect() ?? {};
      if (!ready || (left === stood.current?.[0] && top === stood.current[1])) return;
      stood.current = [left, top];
      ready.moved();
    };
    stood.current = undefined;
    place();
    return () => cancelAnimationFrame(frame);
  }, [open, ready]);
  if (!open) return null;
  const { conversation, aside, kept } = open;
  const hands = conversation.label === 'Chat' ? 'Give to agent' : 'Add to comment';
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
      {!kept && (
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
      )}
      <section
        ref={region}
        className="board-dock"
        aria-label="Whiteboard"
        data-key={key}
        data-wide={wide || undefined}
        data-page={kept}
        data-aside={aside || undefined}
        data-keys={keys || undefined}
        onFocus={() => setKeys(true)}
        onBlur={(event) => {
          if (!event.currentTarget.contains(event.relatedTarget)) setKeys(false);
        }}
        // Escape ends one thing at a time. The component keeps every Escape for itself, so the dock
        // hears it first, and passes on what the board still has to end.
        onKeyDownCapture={(event) => {
          if (event.key !== 'Escape' || event.nativeEvent.isComposing) return;
          if (asking) setAsking(false);
          else if (areas) setAreas(undefined);
          else if (ready?.busy() || kept) return;
          else closeBoard();
          event.preventDefault();
          event.stopPropagation();
        }}
        // A key on the board is not one for the page.
        onKeyDown={(event) => event.stopPropagation()}
      >
        <header className="board-head">
          <Presentation aria-hidden="true" />
          {!kept && <h2>Board</h2>}
          <button
            type="button"
            className="board-of"
            aria-expanded={!!areas}
            disabled={!ready}
            onClick={async () => setAreas(areas ? undefined : await ready?.areas())}
          >
            {kept
              ? 'Areas'
              : conversation.label === 'Chat'
                ? 'This Chat’s board'
                : 'This comment’s board'}
            {count > 1 && (kept ? ` · ${count}` : ` · ${count} areas`)}
          </button>
          {channel?.kept && !kept && (
            <span className="board-kept">
              <KeptPage channel={channel}>
                {`Kept as ${channel.kept.workNumber ?? 'a page'}`}
              </KeptPage>
            </span>
          )}
          <span className="board-space" />
          <button
            type="button"
            className="board-button board-new"
            disabled={!ready}
            aria-label="New area"
            onClick={() => {
              setAreas(undefined);
              ready?.area();
              ready?.focus();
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
          {!kept && (
            <>
              <button
                type="button"
                className="board-icon board-wider"
                aria-label={wide ? 'Show the page beside it' : 'Fill the page'}
                title={wide ? 'Show the page beside it' : 'Fill the page'}
                onClick={() => {
                  setWide(!wide);
                  ready?.focus();
                }}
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
            </>
          )}
        </header>
        <div className="board-body">
          {loaded && loaded.key === key && (
            <BoardCanvas
              key={key}
              items={loaded.items}
              view={loaded.view}
              pictures={{
                add: (file) => loaded.session.channel.addFile(file),
                read: (id) => loaded.session.channel.file(id),
                storing: (stored) => {
                  const { pictures } = loaded.session;
                  pictures.add(stored);
                  void stored.finally(() => pictures.delete(stored));
                },
                late: (items) => addLate(loaded.session, items as unknown as Item[]),
              }}
              readonly={closed}
              dark={dark}
              hand={hand}
              onHand={() => setHand(!hand)}
              onDraw={(items) => {
                const { channel } = loaded.session;
                // The first mark makes the board; looking at an empty one does not.
                if (!channel.items.size && items.every(({ id }) => id === PASSAGE)) return;
                const next = withUnknown(items, channel.items) as unknown as Item[];
                channel.draw(new Map(next.map((item) => [item.id, item])));
                // It is asked again, and the serve says it again if it is still so.
                if (!closed && channel.waits) setNotice(withoutWhy);
                shown.current = channel.items;
              }}
              onView={(view) => keepView(loaded.key, view)}
              onRefused={(why, gone) =>
                (gone ? tellMissed : setNotice)(`The picture is not on the board. ${why}`)
              }
              onAreas={setCount}
              onReady={setReady}
            />
          )}
          {slow && (
            <p role="status" className="board-waits">
              {loaded ? 'Not stored yet: waiting for the connection' : 'Waiting for the connection'}
            </p>
          )}
          {areas && (
            <div className="board-areas" role="group" aria-label="Areas">
              {areas.map((area, at) => (
                <button
                  key={at}
                  type="button"
                  onClick={() => {
                    setAreas(undefined);
                    ready?.show(area.at);
                    ready?.focus();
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
                  ready?.focus();
                }}
              >
                <Plus aria-hidden="true" /> New area
              </button>
              {channel &&
                !kept &&
                (channel.kept || (channel.keeps && shut !== 'COLAB_PAGE_ARCHIVED')) && (
                  <KeepCard key={key} channel={channel} />
                )}
            </div>
          )}
          {/* One sheet at a time has this place: the question, what went wrong, what an agent added. */}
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
          {agent && !asking && !notice && (
            <div className="board-pill board-float" role="status">
              <span className="board-who" aria-hidden="true">
                {agent.by.slice(0, 1).toUpperCase()}
              </span>
              <span>
                {agent.by} {agent.did}
              </span>
              {!closed && (
                <button
                  type="button"
                  className="board-button"
                  aria-label={`Undo what ${agent.by} ${agent.verb}`}
                  onClick={() => {
                    undoing.current = newest;
                    channel.takeBack(drawn);
                    ready!.goBack();
                  }}
                >
                  Undo
                </button>
              )}
              <button
                type="button"
                className="board-button"
                data-first
                onClick={() => settle(key!, newest!)}
              >
                Keep
              </button>
            </div>
          )}
          {notice && !asking && (
            <p role="status" className="board-pill board-float">
              {notice}
              {/* Without the board there would be nothing left that says why. */}
              {loaded && (
                <button
                  type="button"
                  className="board-icon"
                  aria-label="Dismiss"
                  onClick={() => setNotice(undefined)}
                >
                  <X aria-hidden="true" />
                </button>
              )}
            </p>
          )}
        </div>
      </section>
    </>
  );
}
