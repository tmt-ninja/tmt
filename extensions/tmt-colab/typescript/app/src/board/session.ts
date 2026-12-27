// A board's channel for as long as it is needed (#9466). A page has one board on its connection at a
// time. A closed one stays until what was drawn on it is stored and kept, however long that takes, and one that
// is opened again goes on. The next board of the page waits for it: without a connection it could not
// come either.
import { boardOf } from './boards.js';
import type { Item, Items } from './record.js';
import { BoardChannel, type BoardWatcher } from './sync.js';

export interface Session {
  readonly key: string;
  readonly page: string;
  readonly channel: BoardChannel;
  watcher?: BoardWatcher;
  /** The pictures that are on their way to the serve. */
  readonly pictures: Set<Promise<void>>;
}

/** By page: what waits on a page that was left goes out when it is opened again. */
const closing = new Map<string, Session>();
const unfinished = ({ channel, pictures }: Session) =>
  !channel.gone && (channel.unfinished || pictures.size > 0);

/** Nothing if the board was closed while it waited. */
export async function openSession(
  key: string,
  watcher: BoardWatcher,
  wanted: () => boolean,
): Promise<Session | undefined> {
  const [page, board] = boardOf(key);
  while (closing.has(page)) {
    const before = closing.get(page)!;
    if (before.key === key) {
      closing.delete(page);
      before.watcher = watcher;
      return before;
    }
    await new Promise((done) => setTimeout(done, 30));
    if (!wanted()) return undefined;
  }
  const session: Session = {
    key,
    page,
    pictures: new Set(),
    watcher,
    channel: new BoardChannel(page, board, {
      moved: (items) => session.watcher?.moved(items),
      refused: (code, message) => session.watcher?.refused?.(code, message),
      waiting: (waits) => session.watcher?.waiting?.(waits),
      drawn: () => session.watcher?.drawn?.(),
      kept: () => session.watcher?.kept?.(),
    }),
  };
  return session;
}

/** `refused` and `notKept` hear of what the board did not take after it was closed. */
export function closeSession(
  session: Session,
  refused: NonNullable<BoardWatcher['refused']>,
  notKept: (why: string) => void,
) {
  const kept = () => {
    const why = session.channel.keeping?.failed;
    if (why) notKept(why);
  };
  session.watcher = {
    moved: () => undefined,
    // A board that did not open has lost nothing if nothing drawn waited for it.
    refused: (code, message) => {
      if (!session.channel.shut || session.channel.waits) refused(code, message);
    },
    kept,
  };
  closing.set(session.page, session);
  const end = () => {
    if (closing.get(session.page) !== session) return;
    if (unfinished(session)) return void setTimeout(end, 30);
    closing.delete(session.page);
    session.channel.close();
  };
  end();
}

/** A picture that was stored after its board was closed: only that is new, the rest may have moved on. */
export function addLate({ channel, watcher }: Session, late: readonly Item[]) {
  const items: Items = new Map([...channel.items, ...late.map((item) => [item.id, item] as const)]);
  channel.draw(items);
  watcher?.moved(channel.items);
}
