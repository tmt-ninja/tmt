// A board's channel for as long as it is needed (#9466). A page has one board on its connection at a
// time. A closed one stays until what was drawn on it is stored, and one that is opened again goes on.
import { boardOf } from './boards.js';
import type { Item, Items } from './record.js';
import { BoardChannel, type BoardWatcher } from './sync.js';

/** How long the next board waits for the one before it. */
const LEAVING_MS = 3000;

export interface Session {
  readonly key: string;
  readonly channel: BoardChannel;
  watcher?: BoardWatcher;
  /** The pictures that are on their way to the serve. */
  readonly pictures: Set<Promise<void>>;
}

let closing: Session | undefined;
const unfinished = ({ channel, pictures }: Session) => channel.waits || pictures.size > 0;

export async function openSession(key: string, watcher: BoardWatcher): Promise<Session> {
  const before = closing;
  if (before?.key === key) {
    closing = undefined;
    before.watcher = watcher;
    return before;
  }
  const end = performance.now() + LEAVING_MS;
  while (closing && performance.now() < end) await new Promise((done) => setTimeout(done, 30));
  closing?.channel.close();
  closing = undefined;
  const [page, board] = boardOf(key);
  const session: Session = {
    key,
    pictures: new Set(),
    watcher,
    channel: new BoardChannel(page, board, {
      moved: (items) => session.watcher?.moved(items),
      refused: (code, message) => session.watcher?.refused?.(code, message),
      waiting: (waits) => session.watcher?.waiting?.(waits),
    }),
  };
  return session;
}

export function closeSession(session: Session) {
  session.watcher = undefined;
  closing = session;
  const end = () => {
    if (closing !== session) return;
    if (unfinished(session)) return void setTimeout(end, 30);
    closing = undefined;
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
